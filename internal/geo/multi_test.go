package geo

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubResolver returns a fixed result for any IP, optionally after a short
// delay. err != nil makes it fail (simulating a source that can't resolve).
type stubResolver struct {
	code, name string
	err        error
	delay      time.Duration

	closeMu  sync.Mutex
	closed   bool
	closeErr error
}

func (s *stubResolver) Country(_ context.Context, _ string) (string, string, error) {
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	return s.code, s.name, s.err
}

func (s *stubResolver) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.closed = true
	return s.closeErr
}

// TestMultiResolverFirstWins verifies the federation returns the first source's
// valid result and never consults later sources when the first succeeds.
func TestMultiResolverFirstWins(t *testing.T) {
	calls := 0
	primary := &countingResolver{code: "US", name: "United States", n: &calls}
	backup := &countingResolver{code: "GB", name: "United Kingdom", n: &calls}
	m := NewMultiResolver(primary, backup)

	code, name, err := m.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
	assert.Equal(t, "United States", name)
	// Backup was never consulted.
	assert.Equal(t, 1, calls)
}

// TestMultiResolverFallthrough verifies a failing or empty first source falls
// through to the next, and the first error is preserved when all fail.
func TestMultiResolverFallthrough(t *testing.T) {
	empty := &stubResolver{code: "", name: "", err: errors.New("no hit")}
	hitter := &stubResolver{code: "DE", name: "Germany", err: nil}
	m := NewMultiResolver(empty, hitter)

	code, name, err := m.Country(context.Background(), "9.9.9.9")
	require.NoError(t, err)
	assert.Equal(t, "DE", code)
	assert.Equal(t, "Germany", name)
}

// TestMultiResolverAllFail returns the first error when no source resolves.
func TestMultiResolverAllFail(t *testing.T) {
	a := &stubResolver{err: errors.New("a-fail")}
	b := &stubResolver{err: errors.New("b-fail")}
	m := NewMultiResolver(a, b)

	_, _, err := m.Country(context.Background(), "1.1.1.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a-fail")
}

// TestMultiResolverRejectsASNLabels confirms ASN-style codes (GOOGLE,
// CLOUDFLARE) from community DBs are treated as misses by mmdbResolver's
// isISOCountryCode guard — via the multiResolver path a backup source then
// resolves them. We test the guard directly plus the federation shape.
func TestMultiResolverRejectsASNLabels(t *testing.T) {
	// Simulate a Loyalsoldier-style source returning an ASN label.
	asnSource := &stubResolver{code: "GOOGLE", name: "", err: nil}
	// MaxMind-style source returns a real ISO code.
	isoSource := &stubResolver{code: "US", name: "United States", err: nil}
	// Wrap the ASN source so it mirrors mmdbResolver's guard: non-ISO -> error.
	guarded := &isoGuardResolver{inner: asnSource}
	m := NewMultiResolver(guarded, isoSource)

	code, _, err := m.Country(context.Background(), "104.154.186.48")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
}

// TestMultiResolverReplaceHotSwaps confirms Replace swaps the source set and
// closes the old resolvers (hot reload of refreshed MMDBs).
func TestMultiResolverReplaceHotSwaps(t *testing.T) {
	old := &stubResolver{code: "US"}
	m := NewMultiResolver(old)

	_, _, err := m.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)

	next := &stubResolver{code: "GB"}
	m.Replace([]Resolver{next})

	old.closeMu.Lock()
	assert.True(t, old.closed, "old resolver should be closed on Replace")
	old.closeMu.Unlock()

	code, _, err := m.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "GB", code)
}

// TestMultiResolverSourceCount reports the active federated source count.
func TestMultiResolverSourceCount(t *testing.T) {
	m := NewMultiResolver(&stubResolver{}, &stubResolver{}, &stubResolver{})
	assert.Equal(t, 3, m.SourceCount())
	m.Replace([]Resolver{&stubResolver{}})
	assert.Equal(t, 1, m.SourceCount())
}

// TestISOCountryCodeGuard exercises the validator that rejects ASN labels.
func TestISOCountryCodeGuard(t *testing.T) {
	assert.True(t, isISOCountryCode("US"))
	assert.True(t, isISOCountryCode("CN"))
	assert.False(t, isISOCountryCode("GOOGLE"))
	assert.False(t, isISOCountryCode("CLOUDFLARE"))
	assert.False(t, isISOCountryCode(""))
	assert.False(t, isISOCountryCode("USA"))
	assert.False(t, isISOCountryCode("us")) // must be upper-case
}

// --- helpers --------------------------------------------------------------

type countingResolver struct {
	code, name string
	err        error
	n          *int
}

func (c *countingResolver) Country(context.Context, string) (string, string, error) {
	*c.n++
	return c.code, c.name, c.err
}

// isoGuardResolver wraps a stub to apply mmdbResolver's ISO guard, so tests can
// emulate the ASN-label-rejection behavior without a real MMDB.
type isoGuardResolver struct{ inner Resolver }

func (g *isoGuardResolver) Country(ctx context.Context, ip string) (string, string, error) {
	code, name, err := g.inner.Country(ctx, ip)
	if err != nil {
		return "", "", err
	}
	if !isISOCountryCode(code) {
		return "", "", errors.New("not an iso country code")
	}
	return code, name, nil
}
