package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// maxRequestBody caps the size of a JSON request body accepted by decodeJSON.
// 1 MiB is generous for all legitimate API payloads (login, node CRUD, config
// PUT) while preventing memory-exhaustion attacks against public endpoints.
const maxRequestBody = 1 << 20 // 1 MiB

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
//   - Legacy/bootstrap (no username): authenticate against the configured
//     bootstrap-admin password via s.auth.Login. This preserves every existing
//     password-only test fixture (loginOK posts {password,remember} only) and
//     the seeded single-admin deployments.
//   - RBAC (username present): resolve the user via the store, verify the
//     bcrypt password, reject disabled accounts, and either issue a session
//     (2FA off) or issue a 2FA challenge (2FA on) and return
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
	// it from the user store and verify the password + 2FA state here. When
	// the user store is unavailable (e.g. an in-memory test store without
	// users wired) we fall through to the legacy password path so a username
	// against a no-users deployment still authenticates as bootstrap admin.
	username := strings.TrimSpace(body.Username)
	if username != "" && s.store != nil {
		if u, err := s.store.GetUserByUsername(r.Context(), username); err == nil {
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
				challenge := s.auth.IssueChallenge(u.Username, string(u.Role), body.Remember)
				if s.logs != nil {
					s.logs.AppendWith("audit", "POST /api/auth/login -> 2FA challenge", u.Username, ip, s.nowT())
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"requires_2fa":    true,
					"challenge_token": challenge,
				})
				return
			}
			tok, exp := s.auth.IssueSession(u.Username, string(u.Role), body.Remember)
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

	tok, exp, err := s.auth.Login(body.Password, body.Remember, ip)
	if err != nil {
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

// recordLoginFailure records a failed login attempt against the per-IP rate
// limiter via the exported RecordLoginFailure. The username is used only for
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
	username, role, remember, err := s.auth.LookupChallenge(challenge)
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
	// Per-user lock around the backup-code verify-then-revoke. Without this,
	// two concurrent requests submitting the same one-time backup code could
	// both pass VerifyBackupCode before either persists the revoked slice,
	// spending the same code twice (TOCTOU). The lock is per-username so
	// unrelated users are not serialized. We re-read the user under the lock
	// so the verify + revoke + SaveUser sequence is atomic against a
	// concurrent second request for the same user.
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
	// Verify the 2FA code (TOTP first, then backup codes). A backup code is
	// one-time. ConsumeChallengeIf is called AFTER the code verifies but BEFORE
	// any side effects (backup-code revoke), so a concurrent sibling that already
	// consumed the challenge is rejected here without revoking its backup code.
	// This guarantees exactly one backup code is consumed even when two
	// concurrent requests present different valid backup codes against the same
	// challenge token. The userLock serializes same-user requests so only the
	// first ConsumeChallengeIf returns true; different users cannot share a
	// challenge (a challenge is bound to one username at IssueChallenge), so
	// there is no false rejection. LookupChallenge above stays non-destructive
	// so a wrong code does not burn the challenge (mistype tolerance).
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
		// Re-read the user under the per-user lock before revoking so a concurrent
		// request that also matched the same code sees the now-revoked slice and
		// fails VerifyBackupCode.
		fresh, ferr := s.store.GetUserByUsername(r.Context(), username)
		if ferr == nil {
			u = fresh
			backupIdx = store.VerifyBackupCode(u.BackupCodes, code)
		}
		if backupIdx < 0 {
			// The code was already consumed by a concurrent request between
			// our first verify and our re-read. Treat it as a bad code so the
			// caller cannot spend the same one-time code twice.
			s.recordLoginFailure(ip, username, "bad-2fa-code")
			if s.logs != nil {
				s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 401 (backup code already used)", username, ip, s.nowT())
			}
			writeError(w, http.StatusUnauthorized, errInvalid2FACode)
			return
		}
	}
	// The code is verified (TOTP matched or backup code matched). Atomically
	// consume the challenge BEFORE revoking the backup code, so that if a
	// concurrent sibling already consumed the challenge, this caller is rejected
	// here WITHOUT revoking its backup code. The loser's backup code survives
	// for a fresh challenge.
	consumed := s.auth.ConsumeChallengeIf(challenge)
	if !consumed {
		if s.logs != nil {
			s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 401 (challenge already consumed)", username, ip, s.nowT())
		}
		writeError(w, http.StatusUnauthorized, errors.New("2FA challenge already used"))
		return
	}
	// Revoke the used backup code (if the backup-code path was taken). This
	// happens AFTER ConsumeChallengeIf succeeded, so only the winning request
	// revokes. The loser never reaches here — it 401'd above.
	if backupIdx >= 0 {
		u.BackupCodes = append(u.BackupCodes[:backupIdx], u.BackupCodes[backupIdx+1:]...)
		if err := s.store.SaveUser(r.Context(), u); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	tok, exp := s.auth.IssueSession(username, role, remember)
	s.setSessionCookie(w, r, tok, exp)
	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/auth/login/2fa -> 200", username, ip, s.nowT())
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": tok, "expires_at": exp.UTC().Format("2006-01-02T15:04:05Z")})
}

// handleLogout revokes the caller's session.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil {
		s.auth.Logout(bearerToken(r))
	}
	http.SetCookie(w, &http.Cookie{Name: "session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSession reports the authenticated session's expiry and identity
// (rehydration). The middleware has already validated the token; we surface
// the real per-token expiry from the authenticator's SessionFor when present
// (so the frontend countdown reflects the backend, not a far-future stub) and
// the username + role so the UI can gate admin-only affordances (e.g. the Users
// nav item) without an extra round-trip. We keep the far-future fallback for
// the legacy in-memory-only authenticator that does not carry identity.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	tok := tokenFromRequest(r)
	info, ok := s.auth.SessionFor(tok)
	if ok && !info.Expiry.IsZero() {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"expires_at":     info.Expiry.UTC().Format(time.RFC3339),
			"username":       info.Username,
			"role":           info.Role,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "expires_at": "2099-01-01T00:00:00Z"})
}

// --- System (§10) ----------------------------------------------------------

// handleHealth returns the unauth health probe. "ready" is false once the
// server is draining (graceful shutdown in progress) so an external load
// balancer can route traffic away; "draining" mirrors that flag explicitly.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	var httpOK, socksOK bool
	if s.entry != nil {
		httpOK, socksOK = s.entry.Active()
	} else {
		s.cfgMu.RLock()
		httpOK = s.cfg.Entry.HTTPPort > 0
		socksOK = s.cfg.Entry.SOCKSPort > 0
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
		"listener": map[string]any{"http": httpOK, "socks": socksOK},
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

// handleFetch triggers an immediate aggregate fetch across all enabled
// sources via the scheduler (the same path the fetchLoop runs on schedule).
// It returns once the fetch is dispatched; per-source completion arrives via
// /api/events (fetch.start/fetch.done/fetch.error). Use the per-source
// /api/sources/{id}/refresh for finer control.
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
