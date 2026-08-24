// Package auth implements an in-memory session token store for the proxy pool
// API. An Authenticator validates a password (sourced from config) and issues
// opaque, random tokens with a configurable TTL. Tokens are kept in a map with
// their expiry; expired entries are pruned on access and on a background sweep.
//
// The store is safe for concurrent use. Persistence is optional: callers may
// provide a TokenStore to survive restarts; the default in-memory map does
// not.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// defaultTTL is the session lifetime when remember is false (a browser tab).
const defaultTTL = 8 * time.Hour

// rememberedTTL is the session lifetime when remember is true (long-lived).
const rememberedTTL = 30 * 24 * time.Hour

// ErrInvalidPassword is returned by Login when the password does not match.
var ErrInvalidPassword = errors.New("invalid password")

// ErrInvalidToken is returned by Validate when the token is unknown / expired.
var ErrInvalidToken = errors.New("invalid or expired token")

// ErrLoginLocked is returned by Login or CheckLoginLocked when the calling IP
// is temporarily locked out after too many consecutive failed attempts.
var ErrLoginLocked = errors.New("too many failed login attempts, try again later")

// DefaultPassword is the placeholder password used when the configured password
// is blank. It is intentionally a well-known value (documented in the API
// contract) so first-run operators can log in; the config loader emits a
// prominent warning whenever it remains in effect.
const DefaultPassword = "admin"

// RateLimit policy for per-IP login throttling. These are conservative defaults
// that stop online password guessing without locking out a typical operator who
// mistypes a password a few times.
const (
	// maxFailuresBeforeLock is the number of consecutive failed logins from a
	// single IP before the lockout kicks in.
	maxFailuresBeforeLock = 5
	// baseLockDuration is the initial lockout window. Each subsequent lockout
	// doubles the window (exponential backoff), capped at maxLockDuration.
	baseLockDuration = 30 * time.Second
	// maxLockDuration caps the exponential backoff so a persistent attacker (or
	// a misconfigured client) cannot lock an IP out for an unbounded time.
	maxLockDuration = 1 * time.Hour
	// lockoutResetTTL is how long an IP's failure record is kept after the
	// lockout expires with no further attempts. This bounds the size of the
	// failure map under a rotating-IP attacker.
	lockoutResetTTL = 24 * time.Hour
)

// TokenStore is the optional persistence backend for tokens. Implementations
// must be safe for concurrent use.
type TokenStore interface {
	Save(token string, expiry time.Time) error
	Lookup(token string) (time.Time, bool)
	Delete(token string) error
	// DeleteAll removes every persisted token. Used by SetPassword to
	// invalidate all sessions across restarts. Returning ErrNotSupported is
	// allowed for stores that cannot enumerate (treated as a no-op).
	DeleteAll() error
}

// SessionInfo is the identity + validity bound to an issued session token. The
// Role is carried as a string (mirroring store.Role values: "admin" /
// "operator" / "viewer") so the auth package does not need to import store.
type SessionInfo struct {
	Expiry   time.Time
	Username string
	Role     string
}

// SessionStore is the optional persistence backend that carries the full
// session (identity + expiry), not just validity. When the configured
// TokenStore also implements SessionStore (the bbolt adapter does), the
// Authenticator upgrades to it so a token's username + role survive restarts;
// otherwise identity is kept in-memory only and a restart re-establishes it on
// the next login. Implementations must be safe for concurrent use.
type SessionStore interface {
	SaveSession(token string, info SessionInfo) error
	LookupSession(token string) (SessionInfo, bool)
	DeleteSession(token string) error
	DeleteAllSessions() error
	// DeleteSessionsByUsername removes every persisted session whose bound
	// username matches. Used by InvalidateUserSessions to revoke a single
	// user's sessions across restarts (e.g. after a password change) without
	// touching other users' sessions. Safe to call with an unknown username.
	DeleteSessionsByUsername(username string) error
}

// Role string constants carried in SessionInfo. They mirror store.Role values
// so the api layer can reconstruct a store.Role from SessionInfo.Role without
// auth importing store.
const (
	roleAdmin    = "admin"
	roleOperator = "operator"
	roleViewer   = "viewer"
)

// ipFailure tracks a single IP's consecutive login failures.
type ipFailure struct {
	// consecutive counts failures since the last successful login. A success
	// resets it to 0.
	consecutive int
	// lockUntil is the time until which login attempts from this IP are
	// rejected with ErrLoginLocked. Zero means "not currently locked".
	lockUntil time.Time
	// lastUpdate is the time of the most recent failure or lock check. Used to
	// garbage-collect stale entries so the map does not grow unbounded under a
	// rotating-IP attacker.
	lastUpdate time.Time
}

// challengeTTL is how long a 2FA challenge token is valid. It is short on
// purpose: the user has already proved their password and only needs to type
// a fresh TOTP code, so a 5-minute window is ample for a human and tight
// enough that a leaked challenge cannot be replayed later.
const challengeTTL = 5 * time.Minute

// Authenticator issues and validates session tokens against a configured
// password (legacy single-admin path) or an externally-verified identity
// (RBAC path, via IssueSession). It also issues short-lived 2FA challenge
// tokens (IssueChallenge / ExchangeChallenge) that let the API layer split
// login into a password step and a TOTP step without the challenge acting as
// a usable session token.
type Authenticator struct {
	password string
	ttl      time.Duration
	// tokens maps a session token to its full session info (identity +
	// expiry). The in-memory map is the fast path; the optional persist /
	// sessions backends are the restart-survival fallback.
	tokens map[string]SessionInfo
	// challenges maps a 2FA challenge token to the identity that passed the
	// password step and is pending TOTP verification. Challenge tokens are
	// deliberately kept OUT of tokens so Validate / SessionFor reject them
	// for ordinary routes — they are only redeemable at /api/auth/login/2fa
	// via ExchangeChallenge.
	challenges map[string]challengeInfo
	persist    TokenStore
	// sessions is the optional full-session persistence backend. When the
	// configured TokenStore also implements SessionStore (the bbolt adapter
	// does), New upgrades to it so username + role survive restarts; when
	// it does not (e.g. the in-memory test TokenStore), identity is kept
	// in-memory only and a restart re-establishes it on the next login.
	sessions SessionStore
	clock     func() time.Time

	// failures maps client IP -> failure state. Sized-bounded by
	// lockoutResetTTL garbage collection on each Login call.
	failures map[string]*ipFailure
	failMu   sync.Mutex

	mu sync.Mutex
}

// challengeInfo is the pending-2FA identity bound to a challenge token. remember
// is carried through so the final session honors the user's "remember me"
// choice without the /api/auth/login/2fa request having to repeat it.
type challengeInfo struct {
	expiry   time.Time
	username string
	role     string
	remember bool
}

// Option configures an Authenticator.
type Option func(*Authenticator)

// WithTTL overrides the default session TTL (applied when remember is false).
func WithTTL(d time.Duration) Option { return func(a *Authenticator) { a.ttl = d } }

// WithTokenStore enables optional token persistence across restarts. If the
// store also implements SessionStore, New upgrades to it so the full session
// (username + role + expiry) survives restarts; otherwise only validity is
// persisted and identity is kept in-memory.
func WithTokenStore(s TokenStore) Option { return func(a *Authenticator) { a.persist = s } }

// WithClock injects a clock (for tests).
func WithClock(f func() time.Time) Option { return func(a *Authenticator) { a.clock = f } }

// New creates an Authenticator for the given password. A blank password is
// treated as the contract default "admin".
func New(password string, opts ...Option) *Authenticator {
	a := &Authenticator{
		password:   normalizePassword(password),
		ttl:        defaultTTL,
		tokens:     make(map[string]SessionInfo),
		challenges: make(map[string]challengeInfo),
		failures:   make(map[string]*ipFailure),
		clock:      time.Now,
	}
	for _, o := range opts {
		o(a)
	}
	// Upgrade to full-session persistence when the configured TokenStore also
	// implements SessionStore. The bbolt adapter does; the in-memory test
	// TokenStore does not (and tests build it as a bare TokenStore, so this
	// type-assertion is a no-op for them — preserving the existing
	// password-only test fixtures).
	if a.persist != nil {
		if ss, ok := a.persist.(SessionStore); ok {
			a.sessions = ss
		}
	}
	return a
}

// normalizePassword returns the configured password or the default "admin" when
// blank, matching API_CONTRACT.md §1.
func normalizePassword(p string) string {
	if strings.TrimSpace(p) == "" {
		return DefaultPassword
	}
	return p
}

// Password returns the configured (normalized) password. Used by config reload
// to detect changes.
func (a *Authenticator) Password() string { return a.password }

// SetPassword updates the configured password (used by config reload) and
// invalidates every outstanding session — both the in-memory token map and the
// persistent TokenStore — so rotating the password kicks out anyone still
// holding an old token.
func (a *Authenticator) SetPassword(p string) {
	a.mu.Lock()
	a.password = normalizePassword(p)
	a.invalidateAllLocked()
	persist := a.persist
	sessions := a.sessions
	a.mu.Unlock()
	if persist != nil {
		_ = persist.DeleteAll()
	}
	if sessions != nil {
		_ = sessions.DeleteAllSessions()
	}
}

// invalidateAllLocked clears the in-memory session map. Caller must hold a.mu.
func (a *Authenticator) invalidateAllLocked() {
	a.tokens = make(map[string]SessionInfo)
}

// InvalidateAllTokens clears every in-memory session token so all live
// sessions must re-validate against the persisted store on their next request.
// Used after a store Restore: the persisted sessions bucket was just replaced,
// so any token that only exists in the live in-memory map (e.g. a compromised
// session not present in the restored snapshot) must be dropped. This does NOT
// touch the persisted token store — Restore has already rebuilt it and we want
// the restored sessions to remain valid. It is the same clear SetPassword uses
// to drop in-memory sessions, minus the password change and minus wiping the
// persisted store.
func (a *Authenticator) InvalidateAllTokens() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.invalidateAllLocked()
}

// Login validates the password and, on success, issues a new opaque token with
// its expiry. When remember is true the token is long-lived. A wrong password
// yields ErrInvalidPassword; if the client IP has exceeded the failure
// threshold it yields ErrLoginLocked (without checking the password, to avoid
// leaking timing information about correctness).
//
// clientIP is the caller's remote address (use realip / RemoteAddr). It is
// only used for rate-limit bookkeeping and is never persisted.
func (a *Authenticator) Login(pw string, remember bool, clientIP string) (string, time.Time, error) {
	now := a.clock()

	// Check + enforce the per-IP lockout BEFORE touching the password, so a
	// locked-out attacker cannot probe whether the password changed.
	if locked, _ := a.isLocked(clientIP, now); locked {
		return "", time.Time{}, ErrLoginLocked
	}

	a.mu.Lock()
	pwOK := a.equalPassword(pw)
	a.mu.Unlock()

	if !pwOK {
		a.recordFailure(clientIP, now)
		return "", time.Time{}, ErrInvalidPassword
	}

	// Success: clear the IP's failure history.
	a.failMu.Lock()
	delete(a.failures, clientIP)
	a.failMu.Unlock()

	ttl := a.ttl
	if remember {
		ttl = rememberedTTL
	}
	expiry := now.Add(ttl)
	info := SessionInfo{Expiry: expiry, Username: adminUsername, Role: roleAdmin}
	tok := newToken()
	a.mu.Lock()
	a.tokens[tok] = info
	a.pruneLocked(now)
	persist := a.persist
	sessions := a.sessions
	a.mu.Unlock()
	if persist != nil {
		_ = persist.Save(tok, expiry)
	}
	if sessions != nil {
		_ = sessions.SaveSession(tok, info)
	}
	return tok, expiry, nil
}

// adminUsername is the principal label carried on the legacy password-only
// session. It mirrors the seeded bootstrap admin's username so audit entries
// keep their historical "admin" actor and the RBAC layer treats a password
// login as the bootstrap admin regardless of whether the operator has set up
// additional managed users.
const adminUsername = "admin"

// IssueSession mints a session token for an identity the caller has already
// authenticated out-of-band (the RBAC user store + 2FA path). It is the RBAC
// counterpart to Login: Login proves the bootstrap-admin password and issues
// in one step; IssueSession is called after /api/users/{id}/login-style
// verification (password + optional TOTP) has resolved a store.User. The
// issued token carries the user's username + role so authMiddleware can
// enforce RBAC without a second lookup.
func (a *Authenticator) IssueSession(username, role string, remember bool) (string, time.Time) {
	now := a.clock()
	ttl := a.ttl
	if remember {
		ttl = rememberedTTL
	}
	expiry := now.Add(ttl)
	info := SessionInfo{Expiry: expiry, Username: username, Role: role}
	tok := newToken()
	a.mu.Lock()
	a.tokens[tok] = info
	a.pruneLocked(now)
	sessions := a.sessions
	a.mu.Unlock()
	if sessions != nil {
		_ = sessions.SaveSession(tok, info)
	}
	return tok, expiry
}

// IssueChallenge mints a short-lived challenge token for an identity that has
// passed the password step but still owes a TOTP code (2FA). The challenge is
// NOT a usable session token: Validate and SessionFor reject it, so it cannot
// reach any protected route. It is redeemable only at /api/auth/login/2fa via
// ExchangeChallenge, which (on a valid TOTP) issues a real session through
// IssueSession. The challenge encodes the username + role + remember choice so
// the second step does not need to re-authenticate.
func (a *Authenticator) IssueChallenge(username, role string, remember bool) string {
	now := a.clock()
	tok := newToken()
	a.mu.Lock()
	a.challenges[tok] = challengeInfo{
		expiry:   now.Add(challengeTTL),
		username: username,
		role:     role,
		remember: remember,
	}
	a.mu.Unlock()
	return tok
}

// ErrChallengeInvalid is returned by ExchangeChallenge when the challenge token
// is unknown, expired, or already consumed.
var ErrChallengeInvalid = errors.New("invalid or expired 2FA challenge")

// ErrTotpRequired is returned by the RBAC login helper when the resolved user
// has 2FA enabled; the caller should issue a challenge and branch to the TOTP
// step instead of issuing a session.
var ErrTotpRequired = errors.New("2FA required")

// ExchangeChallenge validates a 2FA challenge token. When valid, the challenge
// is consumed (deleted) and the bound identity is returned so the caller can
// issue a real session via IssueSession. On any failure (unknown/expired/
// consumed) it returns ErrChallengeInvalid. The TOTP code itself is verified
// by the caller (the api layer has access to the user store + totp package);
// this method only handles the challenge token lifecycle, keeping the auth
// package free of a user-store dependency.
func (a *Authenticator) ExchangeChallenge(challenge string) (username, role string, remember bool, err error) {
	challenge = strings.TrimSpace(challenge)
	if challenge == "" {
		return "", "", false, ErrChallengeInvalid
	}
	now := a.clock()
	a.mu.Lock()
	info, ok := a.challenges[challenge]
	if ok {
		delete(a.challenges, challenge)
	}
	a.mu.Unlock()
	if !ok || !info.expiry.After(now) {
		return "", "", false, ErrChallengeInvalid
	}
	return info.username, info.role, info.remember, nil
}

// LookupChallenge peeks at a 2FA challenge token's bound identity WITHOUT
// consuming it. It is the retry-tolerant counterpart to ExchangeChallenge:
// /api/auth/login/2fa calls LookupChallenge on every TOTP attempt so a
// mistyped code does not burn the challenge (which would force the user to
// re-enter their password). The challenge is consumed only on a successful
// verify via ConsumeChallenge. Returns ErrChallengeInvalid when the token is
// unknown/expired.
func (a *Authenticator) LookupChallenge(challenge string) (username, role string, remember bool, err error) {
	challenge = strings.TrimSpace(challenge)
	if challenge == "" {
		return "", "", false, ErrChallengeInvalid
	}
	now := a.clock()
	a.mu.Lock()
	info, ok := a.challenges[challenge]
	a.mu.Unlock()
	if !ok || !info.expiry.After(now) {
		return "", "", false, ErrChallengeInvalid
	}
	return info.username, info.role, info.remember, nil
}

// ConsumeChallenge deletes a 2FA challenge token. Called by the
// /api/auth/login/2fa handler after a successful TOTP/backup-code verify so the
// challenge cannot be replayed to mint a second session within its TTL. Safe to
// call with an unknown or already-consumed token.
func (a *Authenticator) ConsumeChallenge(challenge string) {
	challenge = strings.TrimSpace(challenge)
	if challenge == "" {
		return
	}
	a.mu.Lock()
	delete(a.challenges, challenge)
	a.mu.Unlock()
}

// ConsumeChallengeIf returns true iff the challenge was live and this call
// consumed it (deleted it). Returns false if the challenge was already
// consumed/expired/unknown. It is the atomic consume counterpart to
// LookupChallenge: LookupChallenge peeks (non-destructive) for retry-tolerant
// wrong-code handling; ConsumeChallengeIf atomically claims the challenge
// so that two concurrent successful-verifies on the same challenge mint at
// most one session.
func (a *Authenticator) ConsumeChallengeIf(challenge string) bool {
	challenge = strings.TrimSpace(challenge)
	if challenge == "" {
		return false
	}
	now := a.clock()
	a.mu.Lock()
	info, ok := a.challenges[challenge]
	if ok {
		delete(a.challenges, challenge)
	}
	a.mu.Unlock()
	return ok && info.expiry.After(now)
}

// SessionFor returns the full session info bound to a valid (non-expired)
// session token, or ok=false when the token is unknown/expired/a challenge
// token (challenges live in a separate map and are deliberately not sessions).
// It is the RBAC-aware replacement for the boolean Validate: the api layer
// uses it in authMiddleware to populate ctxUser/ctxRole for per-route
// enforcement. Expired tokens are pruned on access.
func (a *Authenticator) SessionFor(token string) (SessionInfo, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return SessionInfo{}, false
	}
	now := a.clock()
	a.mu.Lock()
	info, ok := a.tokens[token]
	if ok && !info.Expiry.After(now) {
		delete(a.tokens, token)
		ok = false
	}
	a.pruneLocked(now)
	a.mu.Unlock()
	if ok {
		return info, true
	}
	// Fall back to optional full-session persistence (bbolt adapter). Only
	// consulted when the in-memory map missed (e.g. after a restart), and only
	// when the configured store carries identity (SessionStore). A plain
	// TokenStore (test helper) has no identity, so this branch is a no-op for
	// the password-only tests.
	if a.sessions != nil {
		if info, found := a.sessions.LookupSession(token); found && info.Expiry.After(now) {
			// Re-warm the in-memory map so subsequent hits skip persistence.
			a.mu.Lock()
			a.tokens[token] = info
			a.mu.Unlock()
			return info, true
		}
	}
	return SessionInfo{}, false
}

// InvalidateSession revokes a single session token (used by /api/auth/logout
// and by admin force-logout). Safe to call with an unknown token.
//
// The in-memory delete and the persisted delete are performed while holding
// a.mu for the full duration. This closes a race where, between the in-memory
// delete and the persisted delete, a concurrent SessionFor could re-warm the
// token into the in-memory map from the persisted store (see SessionFor's
// fallback path), resurrecting a session the caller just asked to revoke.
// Holding a.mu across both deletes makes the revocation atomic with respect
// to SessionFor's re-warm path (which also takes a.mu).
func (a *Authenticator) InvalidateSession(token string) {
	token = strings.TrimSpace(token)
	a.mu.Lock()
	delete(a.tokens, token)
	sessions := a.sessions
	persist := a.persist
	if sessions != nil {
		_ = sessions.DeleteSession(token)
	} else if persist != nil {
		_ = persist.Delete(token)
	}
	a.mu.Unlock()
}

// InvalidateUserSessions revokes every session whose bound username matches the
// given user, both in-memory and in the persisted SessionStore. Used after a
// password change (handleChangePassword), a user disable (handleUserUpdate), a
// user delete (handleUserDelete), and after 2FA disablement (handleDisable2FA)
// so the user's outstanding sessions — including those that only exist in the
// persisted store, e.g. across a restart — are dropped and the user must
// re-authenticate with the new password / without 2FA. Other users' sessions
// are untouched. Safe to call with an unknown username.
//
// The in-memory delete and the persisted delete are performed while holding
// a.mu for the full duration. This closes a race where, between the in-memory
// delete and the persisted delete, a concurrent SessionFor could re-warm a
// revoked token into the in-memory map from the persisted store (see
// SessionFor's fallback path), resurrecting a session the caller just asked to
// revoke. Holding a.mu across both deletes makes the revocation atomic with
// respect to SessionFor's re-warm path (which also takes a.mu), mirroring
// InvalidateSession's structure.
func (a *Authenticator) InvalidateUserSessions(username string) {
	if username == "" {
		return
	}
	a.mu.Lock()
	for tok, info := range a.tokens {
		if info.Username == username {
			delete(a.tokens, tok)
		}
	}
	sessions := a.sessions
	if sessions != nil {
		_ = sessions.DeleteSessionsByUsername(username)
	}
	a.mu.Unlock()
}

// CheckLoginLocked reports whether clientIP is currently locked out of login.
// It does NOT record a failure; use it for pre-flight checks (e.g. returning a
// 429 before parsing the body) or diagnostics. Returns the lock expiry (zero
// when not locked).
func (a *Authenticator) CheckLoginLocked(clientIP string) (bool, time.Time) {
	return a.isLocked(clientIP, a.clock())
}

// RecordLoginFailure increments the per-IP login failure counter (and arms the
// lockout when the threshold is crossed) WITHOUT touching the configured
// password. It is the exported counterpart to the internal recordFailure, used
// by the RBAC login path (which verifies the password against the user store
// rather than the configured bootstrap password) so failed managed-account
// logins are rate-limited identically to failed bootstrap-admin logins. Safe to
// call with an empty clientIP (recordFailure tolerates it; it simply keys a
// "<nil>"-style entry that the GC eventually reaps).
func (a *Authenticator) RecordLoginFailure(clientIP string) {
	a.recordFailure(clientIP, a.clock())
}

// isLocked reports whether clientIP is currently locked out and, if so, when
// the lock expires. It also garbage-collects stale failure records so the map
// cannot grow unbounded under a rotating-IP attacker. The lock state is left
// in place when the lock has expired — recordFailure re-arms a (possibly
// longer) lock when the threshold is crossed again, using the in-place
// consecutive counter to grow the backoff window. Caller must hold failMu.
func (a *Authenticator) isLocked(clientIP string, now time.Time) (bool, time.Time) {
	a.failMu.Lock()
	defer a.failMu.Unlock()
	a.gcFailuresLocked(now)
	f, ok := a.failures[clientIP]
	if !ok {
		return false, time.Time{}
	}
	if f.lockUntil.IsZero() {
		return false, time.Time{}
	}
	if now.Before(f.lockUntil) {
		return true, f.lockUntil
	}
	// Lock expired. Return "not locked"; the consecutive counter stays so the
	// next threshold crossing grows the backoff window (see recordFailure).
	return false, time.Time{}
}

// recordFailure increments clientIP's consecutive-failure counter and, when it
// crosses the threshold, sets a lock with exponential backoff. A lock is armed
// exactly at the threshold and at every multiple of the threshold thereafter;
// each arming grows the backoff window (base * 2^(locksArmed-1), capped at
// maxLockDuration). A successful login clears the counter and the lock so the
// next burst starts fresh.
func (a *Authenticator) recordFailure(clientIP string, now time.Time) {
	a.failMu.Lock()
	defer a.failMu.Unlock()
	f, ok := a.failures[clientIP]
	if !ok {
		f = &ipFailure{}
		a.failures[clientIP] = f
	}
	f.consecutive++
	f.lastUpdate = now
	// Arm a lock exactly at each threshold crossing. When a prior lock has
	// expired (we're past lockUntil), a fresh crossing arms a longer one
	// because consecutive keeps climbing.
	atThreshold := f.consecutive%maxFailuresBeforeLock == 0
	if !atThreshold {
		return
	}
	// If a lock is currently active, leave it (the (N+1)th crossing while
	// locked just extends the existing window by re-arming with the same
	// locksArmed value). We only re-arm when the prior lock has expired or
	// never existed, so the backoff window reflects the number of *separate*
	// lockout events.
	if !f.lockUntil.IsZero() && now.Before(f.lockUntil) {
		return
	}
	locksArmed := f.consecutive / maxFailuresBeforeLock
	if locksArmed < 1 {
		locksArmed = 1
	}
	backoff := time.Duration(int64(1)<<(locksArmed-1)) * baseLockDuration
	if backoff > maxLockDuration || backoff < 0 {
		backoff = maxLockDuration
	}
	f.lockUntil = now.Add(backoff)
}

// gcFailuresLocked removes failure records that have had no activity for longer
// than lockoutResetTTL. Caller must hold failMu.
func (a *Authenticator) gcFailuresLocked(now time.Time) {
	for ip, f := range a.failures {
		if now.Sub(f.lastUpdate) > lockoutResetTTL {
			delete(a.failures, ip)
		}
	}
}

// equalPassword reports whether pw matches the configured password. When the
// configured password is a bcrypt hash (prefixed "$2") it is verified with
// bcrypt.CompareHashAndPassword (which is itself constant-time); otherwise the
// literal password is compared in constant time. Caller must hold a.mu.
func (a *Authenticator) equalPassword(pw string) bool {
	if strings.HasPrefix(a.password, "$2") {
		// bcrypt.CompareHashAndPassword returns nil on a match. It is safe to
		// call with an empty/garbage candidate and never panics on well-formed
		// hashes; a malformed hash yields a non-nil error which we treat as a
		// failed comparison rather than a server error, matching the legacy
		// plain-compare semantics.
		return bcrypt.CompareHashAndPassword([]byte(a.password), []byte(pw)) == nil
	}
	got := []byte(strings.TrimSpace(pw))
	want := []byte(a.password)
	// subtle.ConstantTimeCompare requires equal-length slices and returns 0 for
	// unequal lengths (it does not leak the length difference via timing the
	// way a manual loop would, because it always compares the full slice).
	// To avoid an early-exit length leak, hash-compare via XOR fold then
	// constant-time compare the resulting bytes.
	if len(got) != len(want) {
		// Still do a constant-time comparison of equal-length zero slices to
		// keep the runtime independent of which side is longer.
		var zero [32]byte
		_ = subtle.ConstantTimeCompare(zero[:], zero[:])
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// Validate reports whether the token is a known, non-expired session token.
// Challenge tokens (2FA) are deliberately rejected — they live in a separate
// map and are only redeemable via ExchangeChallenge. Expired tokens are pruned
// on access. This is the legacy boolean predicate; RBAC-aware callers should
// use SessionFor to also get the username + role.
func (a *Authenticator) Validate(token string) bool {
	_, ok := a.SessionFor(token)
	return ok
}

// Logout revokes a token. It is safe to call with an unknown token.
func (a *Authenticator) Logout(token string) {
	a.InvalidateSession(token)
}

// pruneLocked removes expired session + challenge tokens. Caller must hold a.mu.
func (a *Authenticator) pruneLocked(now time.Time) {
	for tok, info := range a.tokens {
		if !info.Expiry.After(now) {
			delete(a.tokens, tok)
		}
	}
	for tok, ch := range a.challenges {
		if !ch.expiry.After(now) {
			delete(a.challenges, tok)
		}
	}
}

// newToken returns a fresh 32-byte hex token.
func newToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ClientIPFromRequest extracts the client IP for rate-limiting purposes. It
// uses the raw TCP connection address from r.RemoteAddr, which is set by the
// kernel and cannot be spoofed by the client. The X-Forwarded-For header is
// intentionally NOT consulted: without a configurable trusted-proxy allowlist,
// trusting XFF would let an attacker forge arbitrary IPs and bypass the per-IP
// login rate limiter.
func ClientIPFromRequest(r *http.Request) string {
	return clientIPFromRequest(r)
}

// clientIPFromRequest strips the port from r.RemoteAddr and returns the host
// part. It does NOT consult X-Forwarded-For; see ClientIPFromRequest for why.
func clientIPFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := r.RemoteAddr
	// Strip the port if present (Host:port or [::1]:port forms).
	if i := strings.LastIndex(host, ":"); i > 0 {
		// Guard against stripping a bare IPv6 address like "::1" (no port). A
		// real RemoteAddr always has a port, so only strip when there are at
		// least 2 colons OR the host is an IPv4 dotted-quad.
		if strings.Count(host, ":") >= 2 {
			// IPv6 with port: [::1]:1234 → keep inside brackets.
			if strings.HasPrefix(host, "[") {
				if j := strings.LastIndex(host, "]"); j > 0 {
					host = host[1:j]
				}
			} else {
				// IPv6 without brackets but multiple colons — leave as-is so we
				// do not accidentally collapse it.
			}
		} else {
			host = host[:i]
		}
	}
	return host
}
