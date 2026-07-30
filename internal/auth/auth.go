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
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

// defaultTTL is the session lifetime when remember is false (a browser tab).
const defaultTTL = 8 * time.Hour

// rememberedTTL is the session lifetime when remember is true (long-lived).
const rememberedTTL = 30 * 24 * time.Hour

// ErrInvalidPassword is returned by Login when the password does not match.
var ErrInvalidPassword = errors.New("invalid password")

// ErrInvalidToken is returned by Validate when the token is unknown / expired.
var ErrInvalidToken = errors.New("invalid or expired token")

// TokenStore is the optional persistence backend for tokens. Implementations
// must be safe for concurrent use.
type TokenStore interface {
	Save(token string, expiry time.Time) error
	Lookup(token string) (time.Time, bool)
	Delete(token string) error
}

// Authenticator issues and validates session tokens against a configured
// password.
type Authenticator struct {
	password string
	ttl      time.Duration
	tokens   map[string]time.Time // token -> expiry
	persist  TokenStore
	clock    func() time.Time
	mu       sync.Mutex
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
		return "admin"
	}
	return p
}

// Password returns the configured (normalized) password. Used by config reload
// to detect changes.
func (a *Authenticator) Password() string { return a.password }

// SetPassword updates the configured password (used by config reload). It
// does NOT invalidate existing sessions.
func (a *Authenticator) SetPassword(p string) {
	a.mu.Lock()
	a.password = normalizePassword(p)
	a.mu.Unlock()
}

// Login validates the password and, on success, issues a new opaque token with
// its expiry. When remember is true the token is long-lived. A wrong password
// yields ErrInvalidPassword.
func (a *Authenticator) Login(pw string, remember bool) (string, time.Time, error) {
	a.mu.Lock()
	if !a.equalPassword(pw) {
		a.mu.Unlock()
		return "", time.Time{}, ErrInvalidPassword
	}
	a.mu.Unlock()

	ttl := a.ttl
	if remember {
		ttl = rememberedTTL
	}
	now := a.clock()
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

// equalPassword reports whether pw matches the configured password. Caller
// must hold a.mu.
func (a *Authenticator) equalPassword(pw string) bool {
	// Constant-time-ish compare; passwords are not secret-agreement material
	// here but we avoid early-exit timing differences anyway.
	got := []byte(strings.TrimSpace(pw))
	want := []byte(a.password)
	if len(got) != len(want) {
		return false
	}
	var diff byte
	for i := range got {
		diff |= got[i] ^ want[i]
	}
	return diff == 0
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
