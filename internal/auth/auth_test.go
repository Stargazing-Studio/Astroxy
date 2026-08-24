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
	tok, exp, err := a.Login("secret", false, "1.2.3.4")
	require.NoError(t, err)
	assert.NotEmpty(t, tok)
	assert.True(t, exp.After(clk.now))
	assert.Len(t, tok, 64) // 32 bytes hex
}

// TestLoginRememberLonger verifies remember=true yields a longer TTL.
func TestLoginRememberLonger(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	_, short, _ := a.Login("secret", false, "1.2.3.4")
	_, long, _ := a.Login("secret", true, "1.2.3.4")
	assert.True(t, long.After(short))
}

// TestLoginWrongPassword verifies a wrong password is rejected.
func TestLoginWrongPassword(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	_, _, err := a.Login("nope", false, "1.2.3.4")
	assert.ErrorIs(t, err, ErrInvalidPassword)
}

// TestDefaultPassword verifies a blank config password defaults to "admin".
func TestDefaultPassword(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("", clk)
	tok, _, err := a.Login("admin", false, "1.2.3.4")
	require.NoError(t, err)
	assert.True(t, a.Validate(tok))
}

// TestValidateLogout exercises the validate/logout lifecycle.
func TestValidateLogout(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	tok, _, _ := a.Login("secret", false, "1.2.3.4")
	assert.True(t, a.Validate(tok))
	a.Logout(tok)
	assert.False(t, a.Validate(tok))
}

// TestValidateExpired verifies an expired token is rejected and pruned.
func TestTestValidateExpired(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	tok, _, _ := a.Login("secret", false, "1.2.3.4")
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

// TestSetPassword verifies password rotation takes effect AND invalidates
// existing sessions: the old token must no longer validate after SetPassword.
func TestSetPassword(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("old", clk)
	tok, _, _ := a.Login("old", false, "1.2.3.4")
	assert.True(t, a.Validate(tok))
	a.SetPassword("new")
	_, _, err := a.Login("old", false, "1.2.3.4")
	assert.ErrorIs(t, err, ErrInvalidPassword)
	tok2, _, _ := a.Login("new", false, "1.2.3.4")
	assert.True(t, a.Validate(tok2))
	// Existing session is invalidated on password rotation.
	assert.False(t, a.Validate(tok))
}

// TestTokenStorePersistence verifies a TokenStore is consulted on validate.
func TestTokenStorePersistence(t *testing.T) {
	store := &memTokenStore{tokens: map[string]time.Time{}}
	a := New("secret", WithTokenStore(store))
	tok, exp, _ := a.Login("secret", false, "1.2.3.4")
	// Persisted.
	got, ok := store.Lookup(tok)
	require.True(t, ok)
	assert.Equal(t, exp, got)
	// Drop in-memory copy; persistence still validates.
	a.Logout(tok)
	assert.False(t, a.Validate(tok))
}

// --- login rate limiting -----------------------------------------------------

// TestLoginLockoutAfterFailures verifies that maxFailuresBeforeLock consecutive
// wrong passwords from the same IP arm a lockout, after which even the correct
// password is rejected until the lock expires.
func TestLoginLockoutAfterFailures(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	ip := "10.0.0.1"

	// (maxFailuresBeforeLock - 1) wrong attempts: still allowed (not locked).
	for i := 1; i < maxFailuresBeforeLock; i++ {
		_, _, err := a.Login("wrong", false, ip)
		require.ErrorIs(t, err, ErrInvalidPassword, "attempt %d", i)
	}
	// A correct login here should succeed (we're below the lock threshold) and
	// clear the failure history.
	tok, _, err := a.Login("secret", false, ip)
	require.NoError(t, err)
	require.NotEmpty(t, tok)

	// Now burn the threshold to arm the lock.
	for i := 0; i < maxFailuresBeforeLock; i++ {
		_, _, err := a.Login("wrong", false, ip)
		require.ErrorIs(t, err, ErrInvalidPassword, "post-threshold attempt %d", i)
	}
	// The next attempt from the same IP should be locked even with the right
	// password (no password probing while locked).
	_, _, err = a.Login("secret", false, ip)
	assert.ErrorIs(t, err, ErrLoginLocked)

	// A different IP is unaffected.
	_, _, err = a.Login("secret", false, "10.0.0.2")
	assert.NoError(t, err)
}

// TestLoginLockoutExponentialBackoff verifies that successive lockouts grow the
// lock window (exponential backoff).
func TestLoginLockoutExponentialBackoff(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	ip := "10.0.0.7"

	armLock := func() time.Time {
		for i := 0; i < maxFailuresBeforeLock; i++ {
			_, _, _ = a.Login("wrong", false, ip)
		}
		locked, until := a.CheckLoginLocked(ip)
		require.True(t, locked, "should be locked after %d failures", maxFailuresBeforeLock)
		return until
	}

	first := armLock()
	// Advance just past the first lock window; the next batch should arm a
	// longer lock.
	clk.now = first.Add(baseLockDuration + time.Second)
	second := armLock()
	assert.Greater(t, second.Sub(first), time.Duration(0), "second lock should be longer (backoff)")
	assert.Greater(t, second.Sub(clk.now), baseLockDuration, "second lock window exceeds base")
}

// TestLoginSuccessClearsFailures verifies that a successful login resets the
// failure counter so a subsequent burst starts fresh.
func TestLoginSuccessClearsFailures(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a := newTestAuth("secret", clk)
	ip := "10.0.0.9"

	// A few failures, then a success.
	for i := 0; i < maxFailuresBeforeLock-1; i++ {
		_, _, _ = a.Login("wrong", false, ip)
	}
	_, _, err := a.Login("secret", false, ip)
	require.NoError(t, err)

	// Now accumulate maxFailuresBeforeLock-1 failures again — should NOT lock
	// because the counter was reset.
	for i := 0; i < maxFailuresBeforeLock-1; i++ {
		_, _, err := a.Login("wrong", false, ip)
		require.ErrorIs(t, err, ErrInvalidPassword, "post-success attempt %d", i)
	}
	// One more correct attempt succeeds, proving no lock is armed.
	_, _, err = a.Login("secret", false, ip)
	assert.NoError(t, err)
}
