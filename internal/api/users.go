package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// --- Users (RBAC, admin-only) ----------------------------------------------
//
// The /api/users* surface is gated to admin by rbacAllowed (see api.go), so
// these handlers do not re-check the role: authMiddleware has already rejected
// any operator/viewer (and API-key callers, which are scoped to /api/distribute*
// before RBAC). Self-protection (an admin cannot delete their own
// account, nor demote or disable the last admin) is enforced here because it is a
// data-integrity concern, not an authorization one.

// userCreateBody is the POST /api/users body. Password is the plaintext password
// the admin is setting for the new account; it is bcrypt-hashed before storage
// and never persisted or returned in the clear.
type userCreateBody struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
	Disabled bool   `json:"disabled"`
}

// userUpdateBody is the PUT /api/users/{id} body. All fields are optional pointers
// so omitted fields are left untouched (partial update). Username is NOT
// mutable here: the user ID is derived from the username (store.UserID), so a
// rename would change the ID and orphan the record. To rename, delete + create.
type userUpdateBody struct {
	Role     *string `json:"role"`
	Disabled *bool   `json:"disabled"`
}

// changePasswordBody is the POST /api/users/{id}/change-password body. The admin
// sets a new plaintext password; it is bcrypt-hashed and stored.
type changePasswordBody struct {
	NewPassword string `json:"new_password"`
}

// enable2FABody is the POST /api/users/{id}/enable-2fa body. The flow is
// two-phase over a single endpoint:
//
//  1. Code absent (or empty): generate a fresh TOTP secret, store it on the user
//     with TotpEnabled=false (a provisional secret does NOT block login — login
//     checks TotpEnabled), and return {secret, otpauth_uri} so the frontend can
//     render a QR. The user imports it into their authenticator app.
//  2. Code present: verify it against the stored secret. On success, set
//     TotpEnabled=true, mint 8 one-time backup codes (bcrypt-hashed for storage,
//     plaintext returned this once), and return {ok, backup_codes}. On failure,
//     the challenge stays provisional and the admin may retry with a new code.
//
// If 2FA is already enabled, the first phase returns 409 (disable first). The
// second phase always works against the currently-stored secret.
type enable2FABody struct {
	Code string `json:"code"`
}

// userDTO is the JSON shape for a managed user. It deliberately omits
// PasswordHash, TotpSecret, and BackupCodes — those are secrets that must never
// be readable over the API. TotpEnabled is surfaced so the UI can show whether
// 2FA is active; the secret itself is returned only once, at enable time.
type userDTO struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Role        string `json:"role"`
	TotpEnabled bool   `json:"totpEnabled"`
	Disabled    bool   `json:"disabled"`
	CreatedAt   string `json:"createdAt"`
}

func toUserDTO(u store.User) userDTO {
	return userDTO{
		ID:          u.ID,
		Username:    u.Username,
		Role:        string(u.Role),
		TotpEnabled: u.TotpEnabled,
		Disabled:    u.Disabled,
		CreatedAt:   formatTime(u.CreatedAt),
	}
}

// backupCodeCount is the number of one-time backup codes minted when 2FA is
// confirmed. 8 is the conventional count (GitHub, Google): enough to recover
// from a lost device a few times without flooding the user.
const backupCodeCount = 8

// errInvalidRole is returned when a user-management payload specifies a role
// other than admin/operator/viewer. The text is documented in API_CONTRACT.md.
var errInvalidRole = errors.New("invalid role (admin|operator|viewer)")

// handleUsersList returns all managed users (admin-only).
func (s *Server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]userDTO, 0, len(users))
	for _, u := range users {
		items = append(items, toUserDTO(u))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// handleUserGet returns a single user (admin-only).
func (s *Server) handleUserGet(w http.ResponseWriter, r *http.Request) {
	u, err := s.getUser(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, toUserDTO(u))
}

// handleUserCreate creates an account without replacing an existing identity.
func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	var body userCreateBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	username := strings.TrimSpace(body.Username)
	if username == "" {
		writeError(w, http.StatusBadRequest, errors.New("username required"))
		return
	}
	if strings.TrimSpace(body.Password) == "" {
		writeError(w, http.StatusBadRequest, errors.New("password required"))
		return
	}
	role := store.Role(strings.TrimSpace(body.Role))
	if !store.ValidRole(role) {
		writeError(w, http.StatusBadRequest, errInvalidRole)
		return
	}
	hash, err := store.HashPassword(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	id := store.UserID(username)
	s.userManageMu.Lock()
	defer s.userManageMu.Unlock()
	u := store.User{
		ID:           id,
		Username:     username,
		PasswordHash: hash,
		Role:         role,
		CreatedAt:    s.nowT(),
		Disabled:     body.Disabled,
	}
	saved, err := s.store.ChangeUser(r.Context(), id, func(current *store.User) (*store.User, error) {
		if current != nil {
			return nil, store.ErrUsernameTaken
		}
		return &u, nil
	})
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, toUserDTO(*saved))
}

// handleUserUpdate applies a partial update to a user (role / disabled). Username
// is immutable. Role changes are guarded by the last-admin rule: an admin
// cannot demote (or disable) the last remaining enabled admin, which would lock
// everyone out of the admin surface.
func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	var body userUpdateBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.userManageMu.Lock()
	defer s.userManageMu.Unlock()
	roleChanged := false
	oldVersion := ""
	u, err := s.changeExistingUser(r, func(current *store.User) error {
		oldVersion = current.SessionVersion
		if body.Role != nil {
			role := store.Role(strings.TrimSpace(*body.Role))
			if !store.ValidRole(role) {
				return errInvalidRole
			}
			roleChanged = role != current.Role
			current.Role = role
		}
		if body.Disabled != nil {
			current.Disabled = *body.Disabled
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrLastAdmin) {
			message := "cannot disable the last admin"
			if roleChanged {
				message = "cannot demote the last admin"
			}
			writeError(w, http.StatusConflict, errors.New(message))
			return
		}
		writeError(w, statusForUserErr(err), err)
		return
	}
	// Revoke the user's outstanding sessions on a disable transition so any
	// live token minted before the suspension stops working immediately.
	// Re-enable does NOT revoke (the security-relevant event is the disable,
	// and re-enabling an account does not invalidate its freshly-issued
	// sessions).
	if body.Disabled != nil && *body.Disabled {
		s.revokeUserVersion(r, u.Username, oldVersion)
		if s.logs != nil {
			s.logs.AppendWith("audit", "PUT /api/users/{id} -> sessions revoked (disabled)", u.Username, auth.ClientIPFromRequest(r), s.nowT())
		}
	}
	// Sessions re-resolve current roles; discard pending login challenges.
	if roleChanged && s.auth != nil {
		s.auth.InvalidateUserChallenges(u.Username)
		if s.logs != nil {
			s.logs.AppendWith("audit", "PUT /api/users/{id} -> challenges revoked (role changed)", u.Username, auth.ClientIPFromRequest(r), s.nowT())
		}
	}
	writeJSON(w, http.StatusOK, toUserDTO(*u))
}

// handleUserDelete removes a user (204). Self-deletion is blocked (an admin
// cannot remove their own account), and the last enabled admin cannot be
// deleted.
func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	s.userManageMu.Lock()
	defer s.userManageMu.Unlock()
	var removed store.User
	_, err := s.store.ChangeUser(r.Context(), chi.URLParam(r, "id"), func(current *store.User) (*store.User, error) {
		if current == nil {
			return nil, store.ErrUserNotFound
		}
		if caller := userFromContext(r.Context()); caller != "" && current.Username == caller {
			return nil, errDeleteSelf
		}
		removed = *current
		return nil, nil
	})
	if err != nil {
		if errors.Is(err, store.ErrLastAdmin) {
			writeError(w, http.StatusConflict, errors.New("cannot delete the last admin"))
			return
		}
		writeError(w, statusForUserErr(err), err)
		return
	}
	s.revokeUserVersion(r, removed.Username, removed.SessionVersion)
	u := removed
	if s.logs != nil {
		s.logs.AppendWith("audit", "DELETE /api/users/{id} -> sessions revoked (deleted)", u.Username, auth.ClientIPFromRequest(r), s.nowT())
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleChangePassword rotates credentials and revokes only the previous session version.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var body changePasswordBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.NewPassword) == "" {
		writeError(w, http.StatusBadRequest, errors.New("new_password required"))
		return
	}
	hash, err := store.HashPassword(body.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	u, unlock, err := s.lockUserForUpdate(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	defer unlock()
	oldVersion := u.SessionVersion
	updated, err := s.changeExistingUser(r, func(current *store.User) error {
		oldVersion = current.SessionVersion
		current.PasswordHash = hash
		current.PasswordChangedAt = s.nowT()
		return nil
	})
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	u = *updated
	s.revokeUserVersion(r, u.Username, oldVersion)
	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/users/{id}/password -> sessions revoked", u.Username, auth.ClientIPFromRequest(r), s.nowT())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleEnable2FA implements the two-phase 2FA enable flow (see enable2FABody).
// Phase 1 (no code): mint + store a provisional secret, return it + the
// otpauth URI. Phase 2 (code): verify, finalize TotpEnabled, mint backup codes.
func (s *Server) handleEnable2FA(w http.ResponseWriter, r *http.Request) {
	var body enable2FABody
	if err := decodeJSON(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	u, unlock, err := s.lockUserForUpdate(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	defer unlock()
	code := strings.TrimSpace(body.Code)

	if u.TotpEnabled {
		// Already enabled. Refuse to re-issue a secret (which would silently
		// invalidate the user's existing authenticator entry); require an
		// explicit disable-2fa first.
		writeError(w, http.StatusConflict, errors.New("2FA already enabled; disable it first"))
		return
	}

	if code == "" {
		// Phase 1: generate (or regenerate) a provisional secret. Store it now
		// so phase 2 can verify against it, but leave TotpEnabled=false so
		// login does not yet require a code.
		secret, gerr := auth.GenerateSecret()
		if gerr != nil {
			writeError(w, http.StatusInternalServerError, gerr)
			return
		}
		updated, err := s.changeExistingUser(r, func(current *store.User) error {
			if current.TotpEnabled {
				return errUserChanged
			}
			current.TotpSecret = secret
			return nil
		})
		if err != nil {
			writeError(w, statusForUserErr(err), err)
			return
		}
		u = *updated
		uri := auth.URI("Astroxy:"+u.Username, secret, "Astroxy")
		writeJSON(w, http.StatusOK, map[string]any{
			"secret":      secret,
			"otpauth_uri": uri,
		})
		return
	}

	// Phase 2: verify the code against the stored provisional secret.
	if u.TotpSecret == "" {
		writeError(w, http.StatusBadRequest, errors.New("no provisional 2FA secret; call enable-2fa without a code first"))
		return
	}
	if !auth.Validate(u.TotpSecret, code) {
		writeError(w, http.StatusBadRequest, errInvalid2FACode)
		return
	}
	// Finalize: enable 2FA + mint one-time backup codes. The codes are bcrypt-
	// hashed for storage and returned in plaintext exactly once.
	plaintext, hashes, gerr := generateBackupCodes(backupCodeCount)
	if gerr != nil {
		writeError(w, http.StatusInternalServerError, gerr)
		return
	}
	_, err = s.changeExistingUser(r, func(current *store.User) error {
		if current.TotpEnabled || current.TotpSecret != u.TotpSecret || current.SessionVersion != u.SessionVersion {
			return errUserChanged
		}
		current.TotpEnabled = true
		current.BackupCodes = hashes
		return nil
	})
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"backup_codes": plaintext,
	})
}

// handleDisable2FA rotates the session version even when 2FA was already off.
func (s *Server) handleDisable2FA(w http.ResponseWriter, r *http.Request) {
	u, unlock, err := s.lockUserForUpdate(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	defer unlock()
	oldVersion := u.SessionVersion
	updated, err := s.changeExistingUser(r, func(current *store.User) error {
		oldVersion = current.SessionVersion
		current.TotpSecret = ""
		current.TotpEnabled = false
		current.BackupCodes = nil
		current.SessionVersion = rand.Text()
		return nil
	})
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	u = *updated
	s.revokeUserVersion(r, u.Username, oldVersion)
	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/users/{id}/disable-2fa -> sessions revoked", u.Username, auth.ClientIPFromRequest(r), s.nowT())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- helpers ---------------------------------------------------------------

// getUser fetches a user by the :id URL param.
func (s *Server) getUser(r *http.Request) (store.User, error) {
	id := chi.URLParam(r, "id")
	return s.store.GetUser(r.Context(), id)
}

// The second read observes any same-user mutation completed while waiting.
func (s *Server) lockUserForUpdate(r *http.Request) (store.User, func(), error) {
	s.userManageMu.RLock()
	u, err := s.getUser(r)
	if err != nil {
		s.userManageMu.RUnlock()
		return store.User{}, nil, err
	}
	lock := s.userLock(u.Username)
	lock.Lock()
	unlock := func() { lock.Unlock(); s.userManageMu.RUnlock() }
	u, err = s.getUser(r)
	if err != nil {
		unlock()
		return store.User{}, nil, err
	}
	return u, unlock, nil
}

// statusForUserErr maps a user-store error to an HTTP status. ErrUserNotFound →
// 404; ErrUsernameTaken → 409 (the caller is trying to claim a username another
// account holds); anything else → 500.
func statusForUserErr(err error) int {
	switch {
	case errors.Is(err, errInvalidRole):
		return http.StatusBadRequest
	case errors.Is(err, store.ErrUserNotFound):
		return http.StatusNotFound
	case errors.Is(err, store.ErrUsernameTaken), errors.Is(err, store.ErrLastAdmin), errors.Is(err, errUserChanged), errors.Is(err, errDeleteSelf):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// generateBackupCodes mints n one-time backup codes. It returns the plaintext
// codes (to show the admin once) and their bcrypt hashes (to store). Each code
// is 5 random bytes rendered as 10 hex chars with a dash in the middle
// (xxxxx-xxxxx) for readability.
func generateBackupCodes(n int) ([]string, []string, error) {
	plaintext := make([]string, 0, n)
	hashes := make([]string, 0, n)
	for i := 0; i < n; i++ {
		var b [5]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, nil, err
		}
		h := hex.EncodeToString(b[:]) // 10 hex chars
		code := h[:5] + "-" + h[5:]
		hash, err := store.HashBackupCode(code)
		if err != nil {
			return nil, nil, err
		}
		plaintext = append(plaintext, code)
		hashes = append(hashes, hash)
	}
	return plaintext, hashes, nil
}

var errUserChanged = store.ErrUserChanged
var errDeleteSelf = errors.New("cannot delete your own account")

func (s *Server) changeExistingUser(r *http.Request, update func(*store.User) error) (*store.User, error) {
	return s.store.ChangeUser(r.Context(), chi.URLParam(r, "id"), func(u *store.User) (*store.User, error) {
		if u == nil {
			return nil, store.ErrUserNotFound
		}
		if err := update(u); err != nil {
			return nil, err
		}
		return u, nil
	})
}

func (s *Server) revokeUserVersion(r *http.Request, username, version string) {
	if s.auth == nil {
		return
	}
	if err := s.auth.InvalidateUserVersion(username, version); err != nil && s.logs != nil {
		s.logs.AppendWith("audit", "session revocation persistence failed: "+err.Error(), username, auth.ClientIPFromRequest(r), s.nowT())
	}
}
