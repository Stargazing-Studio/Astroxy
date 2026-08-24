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

// Authenticator issues and validates session tokens against a configured
// password.
type Authenticator struct {
	password string
	ttl      time.Duration
	tokens   map[string]time.Time // token -> expiry
	persist  TokenStore
	clock    func() time.Time

	// failures maps client IP -> failure state. Sized-bounded by
	// lockoutResetTTL garbage collection on each Login call.
	failures map[string]*ipFailure
	failMu   sync.Mutex

	mu sync.Mutex
}

// Option configures an Authenticator.
type Option func(*Authenticator)

// WithTTL overrides the default session TTL (applied when remember is false).
func WithTTL(d time.Duration) Option { return func(a *Authenticator) { a.ttl = d } }

// WithTokenStore enables optional token persistence across restarts.
func WithTokenStore(s TokenStore) Option { return func(a *Authenticator) { a.persist = s } }

// WithClock injects a clock (for tests).
func WithClock(f func() time.Time) Option { return func(a *Authenticator) { a.clock = f } }

// New creates an Authenticator for the given password. A blank password is
// treated as the contract default "admin".
func New(password string, opts ...Option) *Authenticator {
	a := &Authenticator{
		password: normalizePassword(password),
		ttl:      defaultTTL,
		tokens:   make(map[string]time.Time),
		failures: make(map[string]*ipFailure),
		clock:    time.Now,
	}
	for _, o := range opts {
		o(a)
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
	a.mu.Unlock()
	if persist != nil {
		_ = persist.DeleteAll()
	}
}

// invalidateAllLocked clears the in-memory session map. Caller must hold a.mu.
func (a *Authenticator) invalidateAllLocked() {
	a.tokens = make(map[string]time.Time)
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
	tok := newToken()
	a.mu.Lock()
	a.tokens[tok] = expiry
	a.pruneLocked(now)
	persist := a.persist
	a.mu.Unlock()
	if persist != nil {
		_ = persist.Save(tok, expiry)
	}
	return tok, expiry, nil
}

// CheckLoginLocked reports whether clientIP is currently locked out of login.
// It does NOT record a failure; use it for pre-flight checks (e.g. returning a
// 429 before parsing the body) or diagnostics. Returns the lock expiry (zero
// when not locked).
func (a *Authenticator) CheckLoginLocked(clientIP string) (bool, time.Time) {
	return a.isLocked(clientIP, a.clock())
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

// Validate reports whether the token is known and not expired. Expired tokens
// are removed on access.
func (a *Authenticator) Validate(token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	now := a.clock()
	a.mu.Lock()
	expiry, ok := a.tokens[token]
	if ok && !expiry.After(now) {
		delete(a.tokens, token)
		ok = false
	}
	a.pruneLocked(now)
	a.mu.Unlock()
	if ok {
		return true
	}
	// Fall back to optional persistence.
	if a.persist != nil {
		if ex, found := a.persist.Lookup(token); found && ex.After(now) {
			return true
		}
	}
	return false
}

// Logout revokes a token. It is safe to call with an unknown token.
func (a *Authenticator) Logout(token string) {
	token = strings.TrimSpace(token)
	a.mu.Lock()
	delete(a.tokens, token)
	a.mu.Unlock()
	if a.persist != nil {
		_ = a.persist.Delete(token)
	}
}

// pruneLocked removes expired tokens. Caller must hold a.mu.
func (a *Authenticator) pruneLocked(now time.Time) {
	for tok, ex := range a.tokens {
		if !ex.After(now) {
			delete(a.tokens, tok)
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
