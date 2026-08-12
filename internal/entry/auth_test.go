package entry

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestCheckAuthOpenProxy verifies that with no AuthToken and no APIKeys, every
// presented token is accepted and the matched name is "anon".
func TestCheckAuthOpenProxy(t *testing.T) {
	svc := New(Config{}, &stubSource{})
	name, ok := svc.checkAuth("anything")
	assert.True(t, ok)
	assert.Equal(t, "anon", name)
}

// TestCheckAuthGlobalToken verifies the global AuthToken alone authenticates.
func TestCheckAuthGlobalToken(t *testing.T) {
	svc := New(Config{AuthToken: "pt-global"}, &stubSource{})
	name, ok := svc.checkAuth("pt-global")
	assert.True(t, ok)
	assert.Equal(t, "token", name)

	_, ok = svc.checkAuth("wrong")
	assert.False(t, ok)
}

// TestCheckAuthAPIKeyOnly verifies that with only per-client keys (no global
// token), a matching key authenticates and returns its Name.
func TestCheckAuthAPIKeyOnly(t *testing.T) {
	svc := New(Config{
		APIKeys: []APIKey{
			{Name: "phone", Key: "k-phone"},
			{Name: "laptop", Key: "k-laptop"},
		},
	}, &stubSource{})

	name, ok := svc.checkAuth("k-phone")
	assert.True(t, ok)
	assert.Equal(t, "phone", name)

	name, ok = svc.checkAuth("k-laptop")
	assert.True(t, ok)
	assert.Equal(t, "laptop", name)

	_, ok = svc.checkAuth("k-unknown")
	assert.False(t, ok)
}

// TestCheckAuthGlobalTokenAndAPIKeys verifies both auth methods coexist: a
// client presenting the global token OR any per-client key passes.
func TestCheckAuthGlobalTokenAndAPIKeys(t *testing.T) {
	svc := New(Config{
		AuthToken: "pt-global",
		APIKeys: []APIKey{
			{Name: "phone", Key: "k-phone"},
		},
	}, &stubSource{})

	// Global token.
	name, ok := svc.checkAuth("pt-global")
	assert.True(t, ok)
	assert.Equal(t, "token", name)

	// Per-client key.
	name, ok = svc.checkAuth("k-phone")
	assert.True(t, ok)
	assert.Equal(t, "phone", name)

	// Neither.
	_, ok = svc.checkAuth("nope")
	assert.False(t, ok)
}

// TestCheckAuthEmptyTokenWithAPIKeys verifies that when AuthToken is empty but
// APIKeys is non-empty, the listener is NOT open — only the keys work.
func TestCheckAuthEmptyTokenWithAPIKeys(t *testing.T) {
	svc := New(Config{
		APIKeys: []APIKey{{Name: "phone", Key: "k-phone"}},
	}, &stubSource{})

	// Random token does not pass.
	_, ok := svc.checkAuth("anything")
	assert.False(t, ok, "with APIKeys set but no global token, random tokens must NOT pass")

	// The real key does.
	name, ok := svc.checkAuth("k-phone")
	assert.True(t, ok)
	assert.Equal(t, "phone", name)
}

// TestUpdateAPIKeys verifies UpdateAPIKeys swaps the live key set.
func TestUpdateAPIKeys(t *testing.T) {
	svc := New(Config{
		APIKeys: []APIKey{{Name: "phone", Key: "k-phone"}},
	}, &stubSource{})

	// Initial key works.
	_, ok := svc.checkAuth("k-phone")
	assert.True(t, ok)

	// Hot-swap: replace the key set.
	svc.UpdateAPIKeys([]APIKey{{Name: "laptop", Key: "k-laptop"}})

	// Old key no longer works.
	_, ok = svc.checkAuth("k-phone")
	assert.False(t, ok)

	// New key works.
	name, ok := svc.checkAuth("k-laptop")
	assert.True(t, ok)
	assert.Equal(t, "laptop", name)
}

// TestHasAuth verifies HasAuth reports whether any auth is configured.
func TestHasAuth(t *testing.T) {
	// No auth.
	svc := New(Config{}, &stubSource{})
	assert.False(t, svc.HasAuth())

	// Global token only.
	svc = New(Config{AuthToken: "pt"}, &stubSource{})
	assert.True(t, svc.HasAuth())

	// API keys only.
	svc = New(Config{APIKeys: []APIKey{{Name: "x", Key: "k"}}}, &stubSource{})
	assert.True(t, svc.HasAuth())

	// Both.
	svc = New(Config{AuthToken: "pt", APIKeys: []APIKey{{Name: "x", Key: "k"}}}, &stubSource{})
	assert.True(t, svc.HasAuth())
}

// TestAuthForSocksSentinel verifies authForSocks returns a non-empty sentinel
// when auth is configured, and "" when it is not (gating method selection only;
// the actual compare is via the checkAuth callback).
func TestAuthForSocksSentinel(t *testing.T) {
	// No auth: empty sentinel (no-auth method).
	svc := New(Config{}, &stubSource{})
	assert.Empty(t, svc.authForSocks())

	// With global token: non-empty sentinel (user/pass method).
	svc = New(Config{AuthToken: "pt"}, &stubSource{})
	assert.NotEmpty(t, svc.authForSocks())

	// With API keys: non-empty sentinel.
	svc = New(Config{APIKeys: []APIKey{{Name: "x", Key: "k"}}}, &stubSource{})
	assert.NotEmpty(t, svc.authForSocks())
}
