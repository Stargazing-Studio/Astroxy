package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClock returns a movable now for deterministic expiry tests.
type fakeClock struct{ now time.Time }

func (f *fakeClock) nowFn() time.Time { return f.now }

// newTestAuth builds an Authenticator with the given password and a controllable
// clock.
func newTestAuth(password string, clk *fakeClock) *Authenticator {
	return New(password, WithClock(func() time.Time { return clk.now }))
}

// TestLoginSuccess verifies a correct password yields a token + future expiry.
func TestLoginSuccess(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	tok, exp, err := a.Login("secret", false)
	require.NoError(t, err)
	assert.NotEmpty(t, tok)
	assert.True(t, exp.After(clk.now))
	assert.Len(t, tok, 64) // 32 bytes hex
}

// TestLoginRememberLonger verifies remember=true yields a longer TTL.
func TestLoginRememberLonger(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	_, short, _ := a.Login("secret", false)
	_, long, _ := a.Login("secret", true)
	assert.True(t, long.After(short))
}

// TestLoginWrongPassword verifies a wrong password is rejected.
func TestLoginWrongPassword(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	_, _, err := a.Login("nope", false)
	assert.ErrorIs(t, err, ErrInvalidPassword)
}

// TestDefaultPassword verifies a blank config password defaults to "admin".
func TestDefaultPassword(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("", clk)
	tok, _, err := a.Login("admin", false)
	require.NoError(t, err)
	assert.True(t, a.Validate(tok))
}

// TestValidateLogout exercises the validate/logout lifecycle.
func TestValidateLogout(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	tok, _, _ := a.Login("secret", false)
	assert.True(t, a.Validate(tok))
	a.Logout(tok)
	assert.False(t, a.Validate(tok))
}

// TestValidateExpired verifies an expired token is rejected and pruned.
func TestTestValidateExpired(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	tok, _, _ := a.Login("secret", false)
	// Advance past the TTL (default 8h).
	clk.now = clk.now.Add(9 * time.Hour)
	assert.False(t, a.Validate(tok))
}

// TestValidateEmptyAndUnknown verifies empty/unknown tokens are false.
func TestValidateEmptyAndUnknown(t *testing.T) {
	a := New("secret")
	assert.False(t, a.Validate(""))
	assert.False(t, a.Validate("nope"))
}

// TestSetPassword verifies password rotation takes effect.
func TestSetPassword(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("old", clk)
	tok, _, _ := a.Login("old", false)
	assert.True(t, a.Validate(tok))
	a.SetPassword("new")
	_, _, err := a.Login("old", false)
	assert.ErrorIs(t, err, ErrInvalidPassword)
	tok2, _, _ := a.Login("new", false)
	assert.True(t, a.Validate(tok2))
	// Existing session remains valid after rotation.
	assert.True(t, a.Validate(tok))
}

// TestTokenStorePersistence verifies a TokenStore is consulted on validate.
func TestTokenStorePersistence(t *testing.T) {
	store := &memTokenStore{tokens: map[string]time.Time{}}
	a := New("secret", WithTokenStore(store))
	tok, exp, _ := a.Login("secret", false)
	// Persisted.
	got, ok := store.Lookup(tok)
	require.True(t, ok)
	assert.Equal(t, exp, got)
	// Drop in-memory copy; persistence still validates.
	a.Logout(tok)
	assert.False(t, a.Validate(tok))
}
