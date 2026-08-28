package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
// before RBAC). Self-protection (an admin cannot delete or disable their own
// account, nor demote the last admin) is enforced here because it is a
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

// handleUserCreate creates a managed user (201). The password is hashed; the
// plaintext is never stored. The ID is derived from the username so a re-create
// of the same username is idempotent (the store's username-uniqueness guard
// surfaces a 409 if a different account already holds it).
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
	u := store.User{
		ID:           store.UserID(username),
		Username:     username,
		PasswordHash: hash,
		Role:         role,
		CreatedAt:    s.nowT(),
		Disabled:     body.Disabled,
	}
	if err := s.store.SaveUser(r.Context(), u); err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, toUserDTO(u))
}

// handleUserUpdate applies a partial update to a user (role / disabled). Username
// is immutable. Role changes are guarded by the last-admin rule: an admin
// cannot demote (or disable) the last remaining enabled admin, which would lock
// everyone out of the admin surface.
func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	u, err := s.getUser(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	var body userUpdateBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Serialize against concurrent last-admin-guarded mutations (PUT/DELETE on
	// /api/users). Acquired AFTER the read + decode, BEFORE the isLastEnabledAdmin
	// check, so the ListUsers read and the SaveUser write cannot interleave with
	// a concurrent sibling request and both pass the guard. Held through the
	// SaveUser so the write lands under the same critical section.
	s.userManageMu.Lock()
	defer s.userManageMu.Unlock()
	if body.Role != nil {
		role := store.Role(strings.TrimSpace(*body.Role))
		if !store.ValidRole(role) {
			writeError(w, http.StatusBadRequest, errInvalidRole)
			return
		}
		// Demoting the last enabled admin would leave the console without any
		// admin principal. Block it (the disable flag in the same request, if
		// present, only makes the lockout worse, so the demote guard alone
		// suffices).
		if u.Role == store.RoleAdmin && role != store.RoleAdmin && s.isLastEnabledAdmin(r.Context(), u.ID) {
			writeError(w, http.StatusConflict, errors.New("cannot demote the last admin"))
			return
		}
		u.Role = role
	}
	if body.Disabled != nil {
		// Disabling the last enabled admin would lock out the admin surface.
		if *body.Disabled && u.Role == store.RoleAdmin && !u.Disabled {
			if s.isLastEnabledAdmin(r.Context(), u.ID) {
				writeError(w, http.StatusConflict, errors.New("cannot disable the last admin"))
				return
			}
		}
		u.Disabled = *body.Disabled
	}
	if err := s.store.SaveUser(r.Context(), u); err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	// Revoke the user's outstanding sessions on a disable transition so any
	// live token minted before the suspension stops working immediately.
	// Re-enable does NOT revoke (the security-relevant event is the disable,
	// and re-enabling an account does not invalidate its freshly-issued
	// sessions). Only a disable transition is a revocation event, NOT a plain
	// role edit, so innocuous updates do not churn unrelated sessions.
	if body.Disabled != nil && *body.Disabled {
		if s.auth != nil {
			s.auth.InvalidateUserSessions(u.Username)
		}
		if s.logs != nil {
			s.logs.AppendWith("audit", "PUT /api/users/{id} -> sessions revoked (disabled)", u.Username, auth.ClientIPFromRequest(r), s.nowT())
		}
	}
	writeJSON(w, http.StatusOK, toUserDTO(u))
}

// handleUserDelete removes a user (204). Self-deletion is blocked (an admin
// cannot remove their own account), and the last enabled admin cannot be
// deleted.
func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	u, err := s.getUser(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	// See handleUserUpdate: serialize against concurrent last-admin-guarded
	// mutations. Acquired AFTER the read, BEFORE the isLastEnabledAdmin check,
	// and held through the DeleteUser write.
	s.userManageMu.Lock()
	defer s.userManageMu.Unlock()
	caller := userFromContext(r.Context())
	if caller != "" && u.Username == caller {
		writeError(w, http.StatusConflict, errors.New("cannot delete your own account"))
		return
	}
	if u.Role == store.RoleAdmin && !u.Disabled && s.isLastEnabledAdmin(r.Context(), u.ID) {
		writeError(w, http.StatusConflict, errors.New("cannot delete the last admin"))
		return
	}
	if err := s.store.DeleteUser(r.Context(), u.ID); err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	// Revoke the user's outstanding sessions so any live token minted before
	// the deletion stops working immediately. u.Username is captured BEFORE
	// DeleteUser (DeleteUser does not zero the local u variable). This closes
	// the window where a deleted user's live token keeps working until natural
	// expiry, since authMiddleware only re-validates the token, not the user
	// record.
	if s.auth != nil {
		s.auth.InvalidateUserSessions(u.Username)
	}
	if s.logs != nil {
		s.logs.AppendWith("audit", "DELETE /api/users/{id} -> sessions revoked (deleted)", u.Username, auth.ClientIPFromRequest(r), s.nowT())
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleChangePassword sets a new password for a user (admin reset). The new
// password is bcrypt-hashed. After persisting the new hash, the user's
// outstanding sessions are revoked via InvalidateUserSessions so the user must
// re-authenticate with the new password; other users' sessions are untouched.
// This closes the window where a compromised session survives a password
// rotation.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u, err := s.getUser(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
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
	u.PasswordHash = hash
	u.PasswordChangedAt = s.nowT()
	if err := s.store.SaveUser(r.Context(), u); err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	// Revoke the user's outstanding sessions so the password change takes
	// effect immediately for any live token (including persisted sessions
	// across a restart). Other users are unaffected.
	if s.auth != nil {
		s.auth.InvalidateUserSessions(u.Username)
	}
	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/users/{id}/password -> sessions revoked", u.Username, auth.ClientIPFromRequest(r), s.nowT())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleEnable2FA implements the two-phase 2FA enable flow (see enable2FABody).
// Phase 1 (no code): mint + store a provisional secret, return it + the
// otpauth URI. Phase 2 (code): verify, finalize TotpEnabled, mint backup codes.
func (s *Server) handleEnable2FA(w http.ResponseWriter, r *http.Request) {
	u, err := s.getUser(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	var body enable2FABody
	// Body is optional in phase 1; a missing/empty body is fine.
	_ = decodeJSON(r, &body)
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
		u.TotpSecret = secret
		u.TotpEnabled = false
		if err := s.store.SaveUser(r.Context(), u); err != nil {
			writeError(w, statusForUserErr(err), err)
			return
		}
		uri := auth.URI("Astroxy:"+u.Username, secret, "Astroxy")
		writeJSON(w, http.StatusOK, map[string]any{
			"secret":     secret,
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
		writeError(w, http.StatusUnauthorized, errInvalid2FACode)
		return
	}
	// Finalize: enable 2FA + mint one-time backup codes. The codes are bcrypt-
	// hashed for storage and returned in plaintext exactly once.
	plaintext, hashes, gerr := generateBackupCodes(backupCodeCount)
	if gerr != nil {
		writeError(w, http.StatusInternalServerError, gerr)
		return
	}
	u.TotpEnabled = true
	u.BackupCodes = hashes
	if err := s.store.SaveUser(r.Context(), u); err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"backup_codes": plaintext,
	})
}

// handleDisable2FA clears a user's 2FA state (secret, enabled flag, and any
// remaining backup codes). Used when a user loses their authenticator and an
// admin re-enrolls them, or when 2FA is no longer wanted. After persisting,
// the user's outstanding sessions are revoked via InvalidateUserSessions so any
// session minted under the 2FA-enabled identity is dropped and the user must
// re-authenticate (now without 2FA). This closes the window where a session
// minted while 2FA was enabled survives a 2FA disablement.
func (s *Server) handleDisable2FA(w http.ResponseWriter, r *http.Request) {
	u, err := s.getUser(r)
	if err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	u.TotpSecret = ""
	u.TotpEnabled = false
	u.BackupCodes = nil
	if err := s.store.SaveUser(r.Context(), u); err != nil {
		writeError(w, statusForUserErr(err), err)
		return
	}
	// Revoke the user's outstanding sessions so any token minted while 2FA
	// was enabled is dropped; the user must re-authenticate without 2FA.
	if s.auth != nil {
		s.auth.InvalidateUserSessions(u.Username)
	}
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

// statusForUserErr maps a user-store error to an HTTP status. ErrUserNotFound →
// 404; ErrUsernameTaken → 409 (the caller is trying to claim a username another
// account holds); anything else → 500.
func statusForUserErr(err error) int {
	switch {
	case errors.Is(err, store.ErrUserNotFound):
		return http.StatusNotFound
	case errors.Is(err, store.ErrUsernameTaken):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// isLastEnabledAdmin reports whether at most one enabled admin remains in the
// user store. A disabled or non-admin user is never "the last admin". The count
// includes only enabled admins; a second enabled admin means the caller is not
// the last. The id parameter is accepted for interface symmetry with the
// calling handlers but is not consulted: the guard merely checks the enabled
// admin headcount, so the returned value is independent of which user id is
// passed. Callers that need to assert the user in question is itself an
// enabled admin do that check themselves before calling this helper.
func (s *Server) isLastEnabledAdmin(ctx context.Context, id string) bool {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		// On a store error, fail closed: treat the caller as the last admin so
		// we do not risk a lockout by allowing the operation.
		return true
	}
	enabledAdmins := 0
	for _, u := range users {
		if u.Role == store.RoleAdmin && !u.Disabled {
			enabledAdmins++
		}
	}
	// If at most one enabled admin remains, the caller is the last (or the
	// only) enabled admin and the operation would leave the console without an
	// admin principal.
	return enabledAdmins <= 1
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
