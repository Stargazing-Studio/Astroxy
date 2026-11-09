package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// maxRequestBody caps the size of a JSON request body accepted by decodeJSON.
// 1 MiB is generous for all legitimate API payloads (login, node CRUD, config
// PUT) while preventing memory-exhaustion attacks against public endpoints.
const maxRequestBody = 1 << 20 // 1 MiB

// bootstrapAdminUsername is the principal label of the legacy password-only
// login path. It mirrors auth's adminUsername and the seeded managed admin's
// conventional username: authMiddleware uses it as the fallback identity for a
// token that carries no username.
const bootstrapAdminUsername = "admin"

// --- Auth (§1) -------------------------------------------------------------

// errInvalid2FACode is the stable 401 error for a wrong TOTP/backup code at
// the 2FA step; the text is documented in API_CONTRACT.md.
var errInvalid2FACode = errors.New("invalid 2FA code")

// loginBody is the POST /api/auth/login body. Username is optional: when
// omitted (the legacy form used by every existing test + the bootstrap admin),
// the request authenticates against the configured bootstrap-admin password via
// s.auth.Login. When present, the request authenticates against the RBAC user
// store (s.store.GetUserByUsername) and honors that user's role + 2FA state —
// a TotpEnabled user is issued a challenge and the caller completes the login
// at POST /api/auth/login/2fa instead of receiving a session token here.
type loginBody struct {
	Username string `json:"username,omitempty"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

// handleLogin validates the password and returns a session token + expiry.
// Both success and failure are audited: the actor is not yet established
// (login *establishes* the session, so authMiddleware cannot attribute it),
// so we append audit entries here directly with the client IP and a
// "login"/"login:failed" actor label for accountability.
//
// Two login paths:
//
//   - Bootstrap/legacy (no username): authenticate against the configured
//     bootstrap-admin password via s.auth.Login. This is only reachable while
//     no enabled managed admin account exists; once one does, the
//     username-less form is refused (see resolveUsernameLessLogin), so the
//     managed password, 2FA enrollment, and disabled state govern every login
//     and the bootstrap password cannot be used to bypass them. This preserves
//     the password-only deployments that have not created a managed admin yet.
//   - RBAC (username present, or resolved as above): resolve the user via the
//     store, verify the bcrypt password, reject disabled accounts, and either
//     issue a session (2FA off) or issue a 2FA challenge (2FA on) and return
//     {requires_2fa: true, challenge_token} so the client completes the login
//     at /api/auth/login/2fa.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body loginBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if s.auth == nil {
		// Dev mode: no auth configured; return a dummy token.
		writeJSON(w, http.StatusOK, map[string]any{"token": "dev", "expires_at": "2099-01-01T00:00:00Z"})
		return
	}
	ip := auth.ClientIPFromRequest(r)
	// Pre-flight lockout check so a locked-out client gets a 429 (with the
	// Retry-After hint) before we even parse or probe the password.
	if locked, until := s.auth.CheckLoginLocked(ip); locked {
		retryAfter := int(time.Until(until).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		if s.logs != nil {
			s.logs.AppendWith("audit", "POST /api/auth/login -> 429 (login:locked-out)", "login:locked-out", ip, s.nowT())
		}
		writeError(w, http.StatusTooManyRequests, auth.ErrLoginLocked)
		return
	}

	// RBAC path: a username means the caller wants a managed account. Resolve
	// it from the user store and verify the password + 2FA state here. A
	// username-less request is the legacy bootstrap form: it is only allowed to
	// use the bootstrap password while no managed admin account exists. Once
	// one does, the username-less form is refused outright — see
	// resolveUsernameLessLogin for why refusing (rather than resolving to some
	// admin) is the only choice that cannot be bypassed.
	username := strings.TrimSpace(body.Username)
	denied := false
	if username == "" && s.store != nil {
		username, denied = s.resolveUsernameLessLogin(r.Context())
	}
	if denied {
		s.recordLoginFailure(ip, "", "no-username")
		writeError(w, http.StatusUnauthorized, auth.ErrInvalidPassword)
		return
	}
	if username != "" && s.store != nil {
		s.userManageMu.RLock()
		defer s.userManageMu.RUnlock()
		if u, err := s.store.GetUserByUsername(r.Context(), username); err == nil {
			lock := s.userLock(username)
			lock.Lock()
			defer lock.Unlock()
			u, err = s.store.GetUserByUsername(r.Context(), username)
			if err != nil {
				writeError(w, http.StatusUnauthorized, auth.ErrInvalidPassword)
				return
			}
			if u.Disabled {
				s.recordLoginFailure(ip, username, "disabled")
				writeError(w, http.StatusForbidden, errors.New("account disabled"))
				return
			}
			if !store.VerifyPassword(u.PasswordHash, body.Password) {
				s.recordLoginFailure(ip, username, "bad-password")
				writeError(w, http.StatusUnauthorized, auth.ErrInvalidPassword)
				return
			}
			// Password OK. If 2FA is enabled, issue a challenge and defer the
			// session to the second step. The challenge carries the identity
			// (username + role + remember) so /api/auth/login/2fa does not
			// need to re-authenticate.
			if u.TotpEnabled {
				challenge := s.auth.IssueUserChallenge(u.Username, string(u.Role), u.SessionVersion, body.Remember)
				if s.logs != nil {
					s.logs.AppendWith("audit", "POST /api/auth/login -> 2FA challenge", u.Username, ip, s.nowT())
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"requires_2fa":    true,
					"challenge_token": challenge,
				})
				return
			}
			tok, exp, err := s.auth.CreateUserSession(r.Context(), u.Username, string(u.Role), u.SessionVersion, body.Remember)
			if err != nil {
				if errors.Is(err, auth.ErrSessionInvalid) {
					writeError(w, http.StatusUnauthorized, auth.ErrSessionInvalid)
				} else {
					writeError(w, http.StatusServiceUnavailable, auth.ErrSessionUnavailable)
				}
				return
			}
			if verifyErr := s.loginVersionCurrent(r, u); verifyErr != nil {
				_ = s.auth.InvalidateSession(tok)
				status := http.StatusUnauthorized
				if errors.Is(verifyErr, errAccountUnavailable) {
					status = http.StatusServiceUnavailable
				}
				writeError(w, status, verifyErr)
				return
			}
			s.setSessionCookie(w, r, tok, exp)
			if s.logs != nil {
				s.logs.AppendWith("audit", "POST /api/auth/login -> 200", u.Username, ip, s.nowT())
			}
			writeJSON(w, http.StatusOK, map[string]any{"token": tok, "expires_at": exp.UTC().Format("2006-01-02T15:04:05Z")})
			return
		}
		// User not found. Older builds fell through to the legacy bootstrap
		// path here, but that leaks username existence: a typo'd username
		// gets a different error (or even succeeds against the bootstrap
		// password) than a wrong password for a real user, letting an
		// attacker enumerate accounts. Treat an unknown-but-supplied
		// username the same as a wrong password — record a bad-password
		// failure against the IP limiter and return ErrInvalidPassword —
		// so the response is indistinguishable from the wrong-password
		// branch above. The legacy bootstrap path is only reached when the
		// caller did NOT supply a username (body.Username == ""), which
		// preserves the RBAC-rollout UX for password-only deployments.
		//
		// Audit-side enumeration closure: BOTH the unknown-user branch here
		// and the known-user wrong-password branch above write the SAME
		// audit label via recordLoginFailure(ip, username, "bad-password")
		// — i.e. "POST /api/auth/login -> 401 (bad-password)". No separate
		// "login:unknown-user" audit entry is emitted, so the audit trail
		// cannot distinguish "user does not exist" from "user exists but
		// wrong password" — an auditor reading the logs sees only the
		// unified "bad-password" label for both cases. Other failure labels
		// (disabled, login:locked-out, login:failed) are intentionally left
		// as-is: they do not reveal user existence on their own.
		if s.store != nil {
			s.recordLoginFailure(ip, username, "bad-password")
			writeError(w, http.StatusUnauthorized, auth.ErrInvalidPassword)
			return
		}
	}

	tok, exp, err := s.auth.LoginContext(r.Context(), body.Password, body.Remember, ip)
	if err != nil {
		if errors.Is(err, auth.ErrSessionUnavailable) {
			writeError(w, http.StatusServiceUnavailable, auth.ErrSessionUnavailable)
			return
		}
		if errors.Is(err, auth.ErrLoginLocked) {
			retryAfter := 30
			if locked, until := s.auth.CheckLoginLocked(ip); locked {
				ra := int(time.Until(until).Seconds())
				if ra > 0 {
					retryAfter = ra
				}
			}
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			if s.logs != nil {
				s.logs.AppendWith("audit", "POST /api/auth/login -> 429 (login:locked-out)", "login:locked-out", ip, s.nowT())
			}
			writeError(w, http.StatusTooManyRequests, err)
			return
		}
		// The legacy Login path already recorded the per-IP failure internally
		// (its recordFailure side-effect), so do NOT double-count via
		// recordLoginFailure here — that would halve the lockout threshold.
		if s.logs != nil {
			s.logs.AppendWith("audit", "POST /api/auth/login -> 401 (login:failed)", "login:failed", ip, s.nowT())
		}
		writeError(w, http.StatusUnauthorized, err)
		return
	}
	// Also set a session cookie for browsers that prefer it. SameSite=Strict
	// prevents the cookie from being sent on cross-site requests (CSRF
	// defense-in-depth: even with a credentialed CORS allowlist, a third-party
	// site cannot ride the user's session).
	s.setSessionCookie(w, r, tok, exp)
	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/auth/login -> 200 (admin)", "admin", ip, s.nowT())
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": tok, "expires_at": exp.UTC().Format("2006-01-02T15:04:05Z")})
}

// resolveUsernameLessLogin decides what a username-less POST /api/auth/login
// means. It returns the managed username to authenticate as, or denied=true
// when the request must be refused with the managed path's invalid-credential
// response.
//
// The question it answers is "does ANY enabled managed administrator exist?",
// NOT "is there an account called admin?". Keying the gate on the literal name
// meant an operator who deleted the seeded `admin` and created their admins
// under other usernames reopened the bypass the gate exists to close: the
// lookup missed, the request fell through to the bootstrap password, and an
// enrolled 2FA/rotated password on the real admins could be sidestepped by
// simply omitting the username. Any enabled admin found by role+Disabled
// closes the gate, whatever it is called.
//
// Refusing (rather than resolving to "an" admin) is deliberate: with the name
// no longer fixed there is no way to know WHICH admin the caller means, and
// silently picking one would let the bootstrap password try against arbitrary
// accounts and would let a single-admin installation have its admin chosen by
// ordering. Refusal cannot be bypassed; a guess can.
//
// Fail CLOSED: only a definite "no enabled managed admin" (a successful
// ListUsers with no matching record) keeps the caller on the legacy bootstrap
// path. A read error, a cancelled request ctx, or any other failure is treated
// as "an admin may exist" and refuses — treating an error as absence would
// silently reopen the bypass whenever the store hiccups.
//
// Note the asymmetry with the managed path below: there a string role that is
// not "admin" falls back to viewer privilege, while here a role other than
// admin does NOT count as an admin holding the gate open. Both choices are
// fail-closed, which is the only property this gate needs.
func (s *Server) resolveUsernameLessLogin(ctx context.Context) (username string, denied bool) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return "", true
	}
	for _, u := range users {
		if u.Role == store.RoleAdmin && !u.Disabled {
			return "", true
		}
	}
	return "", false
}

// recordLoginFailure records a failed login attempt against the per-IP rate
// audit attribution; the rate-limit key is always the client IP. Failures from
// the RBAC path are recorded so the lockout protects the managed-account
// surface the same way it protects the bootstrap password.
func (s *Server) recordLoginFailure(ip, username, reason string) {
	if s.auth == nil {
		return
	}
	s.auth.RecordLoginFailure(ip)
	if s.logs != nil && username != "" {
		s.logs.AppendWith("audit", "POST /api/auth/login -> 401 ("+reason+")", username, ip, s.nowT())
	}
}

// setSessionCookie writes the HttpOnly session cookie for browser callers.
// SameSite=Strict prevents the cookie from being sent on cross-site requests
// (CSRF defense-in-depth: even with a credentialed CORS allowlist, a
// third-party site cannot ride the user's session). Secure is set when the
// request arrived over TLS.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, tok string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: "session", Value: tok, Path: "/", HttpOnly: true,
		Expires: exp, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil,
	})
}

// login2FABody is the POST /api/auth/login/2fa body. challenge_token is the
// token returned by the first login step; code is the 6-digit TOTP code OR a
// one-time backup code (the verify path tries TOTP first, then backup codes).
type login2FABody struct {
	ChallengeToken string `json:"challenge_token"`
	Code           string `json:"code"`
}

// handleLogin2FA completes a two-step 2FA login. The caller already proved
// their password at /api/auth/login and received a challenge token bound to
// their identity; here they submit a TOTP code (or a backup code). On success
// the challenge is consumed and a real session is issued. The challenge is
// peeked (LookupChallenge) rather than consumed up-front so a mistyped code
// does NOT burn the challenge — the user can retry within the challenge TTL.
// On a successful verify the challenge is consumed via ConsumeChallenge so it
// cannot be replayed to mint a second session.
func (s *Server) handleLogin2FA(w http.ResponseWriter, r *http.Request) {
	var body login2FABody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if s.auth == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("auth not configured"))
		return
	}
	ip := auth.ClientIPFromRequest(r)
	// Pre-flight lockout check so a locked-out client gets a 429 (with the
	// Retry-After hint) before we even look up the challenge or probe the
	// TOTP code. This mirrors handleLogin's gate: without it, an attacker who
	// obtained a valid challenge token (phished/leaked password) could submit
	// unlimited 6-digit TOTP guesses at this endpoint and brute-force the code
	// within the 5-minute challenge TTL.
	if locked, until := s.auth.CheckLoginLocked(ip); locked {
		retryAfter := int(time.Until(until).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		if s.logs != nil {
			s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 429 (login:locked-out)", "login:2fa", ip, s.nowT())
		}
		writeError(w, http.StatusTooManyRequests, auth.ErrLoginLocked)
		return
	}
	challenge := strings.TrimSpace(body.ChallengeToken)
	code := strings.TrimSpace(body.Code)
	identity, err := s.auth.ChallengeFor(challenge)
	username, remember := identity.Username, identity.Remember
	if err != nil {
		if s.logs != nil {
			s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 401 (bad challenge)", "login:2fa", ip, s.nowT())
		}
		writeError(w, http.StatusUnauthorized, err)
		return
	}
	// Resolve the user to verify the code against their stored secret + backup
	// codes. A missing user (deleted between the two steps) is an auth failure.
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("user store not configured"))
		return
	}
	s.userManageMu.RLock()
	defer s.userManageMu.RUnlock()
	userLock := s.userLock(username)
	userLock.Lock()
	defer userLock.Unlock()
	u, err := s.store.GetUserByUsername(r.Context(), username)
	if err != nil {
		if s.logs != nil {
			s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 401 (user gone)", username, ip, s.nowT())
		}
		writeError(w, http.StatusUnauthorized, store.ErrUserNotFound)
		return
	}
	if u.SessionVersion != identity.Version || !u.TotpEnabled {
		writeError(w, http.StatusUnauthorized, auth.ErrChallengeInvalid)
		return
	}
	if u.Disabled {
		writeError(w, http.StatusForbidden, errAccountDisabled)
		return
	}
	backupIdx := -1
	if !auth.Validate(u.TotpSecret, code) {
		backupIdx = store.VerifyBackupCode(u.BackupCodes, code)
		if backupIdx < 0 {
			// Wrong code: record the failure against the per-IP lockout so the
			// 2FA step enjoys the same exponential-backoff throttle as the
			// password step. The challenge is peeked (not consumed) upstream
			// for mistype tolerance, so the rate limiter is the bound that
			// stops online TOTP brute-force — not challenge consumption.
			s.recordLoginFailure(ip, username, "bad-2fa-code")
			if s.logs != nil {
				s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 401 (bad code)", username, ip, s.nowT())
			}
			writeError(w, http.StatusUnauthorized, errInvalid2FACode)
			return
		}

	}
	// Claim this challenge before consuming a shared backup code.
	consumed := s.auth.ConsumeChallengeIf(challenge)
	if !consumed {
		if s.logs != nil {
			s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 401 (challenge already consumed)", username, ip, s.nowT())
		}
		writeError(w, http.StatusUnauthorized, errors.New("2FA challenge already used"))
		return
	}
	if backupIdx >= 0 {
		matchedHash := u.BackupCodes[backupIdx]
		updated, changeErr := s.store.ChangeUser(r.Context(), u.ID, func(current *store.User) (*store.User, error) {
			if current == nil || current.Disabled || !current.TotpEnabled || current.SessionVersion != identity.Version || current.TotpSecret != u.TotpSecret {
				return nil, auth.ErrChallengeInvalid
			}
			for i, hash := range current.BackupCodes {
				if hash == matchedHash {
					current.BackupCodes = append(current.BackupCodes[:i], current.BackupCodes[i+1:]...)
					return current, nil
				}
			}
			return nil, errInvalid2FACode
		})
		if changeErr != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(changeErr, auth.ErrChallengeInvalid) || errors.Is(changeErr, errInvalid2FACode) {
				status = http.StatusUnauthorized
			}
			writeError(w, status, changeErr)
			return
		}
		u = *updated
	}
	tok, exp, err := s.auth.CreateUserSession(r.Context(), username, string(u.Role), identity.Version, remember)
	if err != nil {
		if errors.Is(err, auth.ErrSessionInvalid) {
			writeError(w, http.StatusUnauthorized, auth.ErrSessionInvalid)
		} else {
			writeError(w, http.StatusServiceUnavailable, auth.ErrSessionUnavailable)
		}
		return
	}
	if verifyErr := s.loginVersionCurrent(r, u); verifyErr != nil {
		_ = s.auth.InvalidateSession(tok)
		status := http.StatusUnauthorized
		if errors.Is(verifyErr, errAccountUnavailable) {
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, verifyErr)
		return
	}
	s.setSessionCookie(w, r, tok, exp)
	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 200", username, ip, s.nowT())
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": tok, "expires_at": exp.UTC().Format("2006-01-02T15:04:05Z")})
}

// handleLogout revokes the caller's session. It resolves the token through the
// same locations authMiddleware accepts (Bearer header, session cookie, then
// ?token= query) so a cookie-authenticated browser logout actually revokes the
// server-side session — reading only the Bearer header would leave the cookie's
// token valid after a "successful" logout.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil {
		if err := s.auth.Logout(tokenFromRequest(r)); err != nil && s.logs != nil {
			s.logs.AppendWith("audit", "logout was not persisted (session may survive a restart): "+err.Error(),
				userFromContext(r.Context()), auth.ClientIPFromRequest(r), s.nowT())
		}
	}
	http.SetCookie(w, &http.Cookie{Name: "session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSession returns the identity already authorized by the middleware.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	info, ok := r.Context().Value(ctxSession).(auth.SessionInfo)
	if !ok {
		writeError(w, http.StatusUnauthorized, errSessionUnauthorized)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"expires_at":    info.Expiry.UTC().Format(time.RFC3339),
		"username":      info.Username,
		"role":          info.Role,
	})
}

// --- System (§10) ----------------------------------------------------------

// handleHealth returns the unauth health probe. "ready" is false once the
// server is draining (graceful shutdown in progress) so an external load
// balancer can route traffic away; "draining" mirrors that flag explicitly.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	listeners := entry.ListenerStatus{MixedPorts: []int{}}
	if s.entry != nil {
		if detailed, ok := s.entry.(interface{ ListenerStatus() entry.ListenerStatus }); ok {
			listeners = detailed.ListenerStatus()
		} else {
			listeners.HTTP, listeners.SOCKS = s.entry.Active()
		}
	} else {
		s.cfgMu.RLock()
		listeners.HTTP = s.cfg.Entry.HTTPPort > 0
		listeners.SOCKS = s.cfg.Entry.SOCKSPort > 0
		s.cfgMu.RUnlock()
	}
	draining := s.draining.Load()
	// While draining (graceful shutdown in progress) return HTTP 503 so an
	// external probe / load balancer / Docker healthcheck stops sending
	// traffic. The body is unchanged (ok:true, ready:false, draining:true) so
	// a human reading the JSON can still see the diagnostic fields; only the
	// status code flips. Non-draining stays 200.
	status := http.StatusOK
	if draining {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{
		"ok":       true,
		"ready":    !draining,
		"draining": draining,
		"mode":     s.currentMode(),
		"version":  version,
		"uptime_s": int(s.nowT().Sub(startTime).Seconds()),
		"listener": listeners,
	})
}

// handleVersion returns the build identifiers (unauth).
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	gv := goVersion
	if gv == "" {
		gv = "go1.26"
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": version, "build": build, "goVersion": gv})
}

// --- Operator controls -----------------------------------------------------

// handleFetch waits for all enabled sources; refresh-all returns a background job instead.
func (s *Server) handleFetch(w http.ResponseWriter, r *http.Request) {
	if s.sched == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("scheduler not configured"))
		return
	}
	if err := s.sched.TriggerFetch(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// drainBody is the POST /api/drain request body.
type drainBody struct {
	Drain bool `json:"drain"`
}

// handleDrain toggles the server's draining flag. When drain=true, /api/health
// reports ready=false so an external load balancer stops sending traffic
// before the process shuts down. When drain=false, the server returns to
// ready. Returns the resulting draining state for confirmation.
func (s *Server) handleDrain(w http.ResponseWriter, r *http.Request) {
	var body drainBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.SetDraining(body.Drain)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "draining": s.draining.Load()})
}

// --- Stats (§2) ------------------------------------------------------------

// statsDTO matches the v2 contract stats shape.
type statsDTO struct {
	Mode                 string         `json:"mode"`
	TotalNodes           int            `json:"totalNodes"`
	HealthyNodes         int            `json:"healthyNodes"`
	PendingNodes         int            `json:"pendingNodes"`
	UnavailableNodes     int            `json:"unavailableNodes"`
	BlacklistedNodes     int            `json:"blacklistedNodes"`
	DisabledNodes        int            `json:"disabledNodes"`
	CurrentUploadSpeed   float64        `json:"currentUploadSpeed"`
	CurrentDownloadSpeed float64        `json:"currentDownloadSpeed"`
	TotalUpload          uint64         `json:"totalUpload"`
	TotalDownload        uint64         `json:"totalDownload"`
	ByStatus             map[string]int `json:"byStatus"`
	ByProtocol           map[string]int `json:"byProtocol"`
	ByRegion             map[string]int `json:"byRegion"`
	ByCountry            map[string]int `json:"byCountry"`
	ByTier               map[string]int `json:"byTier"`
	ProbeSuccessCount    int            `json:"probeSuccessCount"`
	ProbeFailureCount    int            `json:"probeFailureCount"`
	ForwardSuccessCount  int64          `json:"forwardSuccessCount"`
	ForwardFailureCount  int64          `json:"forwardFailureCount"`
}

// handleStats aggregates the store + metrics into the v2 stats shape.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	stats := statsDTO{
		Mode:       s.currentMode(),
		ByStatus:   map[string]int{},
		ByProtocol: map[string]int{},
		ByRegion:   map[string]int{},
		ByCountry:  map[string]int{},
		ByTier:     map[string]int{},
	}
	for _, region := range geo.Regions {
		stats.ByRegion[region] = 0
	}
	for _, p := range ps {
		stats.TotalNodes++
		stats.ProbeSuccessCount += p.SuccessCount
		stats.ProbeFailureCount += p.FailureCount
		st := string(p.CurrentStatus())
		stats.ByStatus[st]++
		switch model.NodeStatus(st) {
		case model.StatusHealthy:
			stats.HealthyNodes++
		case model.StatusPending:
			stats.PendingNodes++
		case model.StatusUnavailable:
			stats.UnavailableNodes++
		case model.StatusBlacklisted:
			stats.BlacklistedNodes++
		case model.StatusDisabled:
			stats.DisabledNodes++
		}
		proto := protocolLabel(p.Scheme)
		stats.ByProtocol[proto]++
		region := p.Region
		if region == "" {
			region = geo.RegionOf(p.Country)
		}
		stats.ByRegion[region]++
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		stats.ByCountry[c]++
		stats.ByTier[model.SpeedTier(p.LatencyMs)]++
	}
	if s.metrics != nil {
		stats.TotalUpload, stats.TotalDownload = s.metrics.Totals()
		for _, snapshot := range s.metrics.AllSnapshots() {
			stats.ForwardSuccessCount += snapshot.SuccessCount
			stats.ForwardFailureCount += snapshot.FailureCount
		}
		if s.listenerActive() {
			stats.CurrentUploadSpeed, stats.CurrentDownloadSpeed = s.metrics.CurrentSpeeds()
		}
	}
	writeJSON(w, http.StatusOK, stats)
}

// decodeJSON decodes a JSON request body into v. The body is capped at
// maxRequestBody (1 MiB) to prevent memory-exhaustion attacks on public
// endpoints like /api/auth/login.
func decodeJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return errors.New("empty body")
	}
	r.Body = http.MaxBytesReader(nil, r.Body, maxRequestBody)
	return json.NewDecoder(r.Body).Decode(v)
}

func (s *Server) loginVersionCurrent(r *http.Request, u store.User) error {
	current, err := s.store.GetUser(r.Context(), u.ID)
	if errors.Is(err, store.ErrUserNotFound) {
		return auth.ErrSessionInvalid
	}
	if err != nil {
		return errAccountUnavailable
	}
	if current.Disabled || current.SessionVersion != u.SessionVersion || current.PasswordHash != u.PasswordHash || current.TotpEnabled != u.TotpEnabled || current.TotpSecret != u.TotpSecret {
		return auth.ErrSessionInvalid
	}
	return nil
}
