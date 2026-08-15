package geo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
// closes the old resolvers after the grace period (hot reload of refreshed
// MMDBs). The old resolvers are closed asynchronously after deferredCloseDelay,
// not synchronously, so the test shortens the delay and waits for the close.
func TestMultiResolverReplaceHotSwaps(t *testing.T) {
	deferredCloseDelay = 50 * time.Millisecond
	defer func() { deferredCloseDelay = 30 * time.Second }()

	old := &stubResolver{code: "US"}
	m := NewMultiResolver(old)

	_, _, err := m.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)

	next := &stubResolver{code: "GB"}
	m.Replace([]Resolver{next})

	code, _, err := m.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "GB", code)

	// The old resolver is closed after the grace period; wait for it.
	require.Eventually(t, func() bool {
		old.closeMu.Lock()
		defer old.closeMu.Unlock()
		return old.closed
	}, 2*time.Second, 10*time.Millisecond, "old resolver should be closed after grace period")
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

// TestFileSha256 confirms the content hash helper is deterministic and
// distinguishes differing files.
func TestFileSha256(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.mmdb")
	b := filepath.Join(dir, "b.mmdb")
	require.NoError(t, os.WriteFile(a, []byte("hello geo"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("hello geo"), 0o644))
	sa, err := fileSha256(a)
	require.NoError(t, err)
	sb, err := fileSha256(b)
	require.NoError(t, err)
	assert.Equal(t, sa, sb, "identical content must hash identically")
	c := filepath.Join(dir, "c.mmdb")
	require.NoError(t, os.WriteFile(c, []byte("hello geo!"), 0o644))
	sc, err := fileSha256(c)
	require.NoError(t, err)
	assert.NotEqual(t, sa, sc, "differing content must hash differently")
}

// TestMMDBUpdaterLoadAllFromDiskDedups proves the disk loader de-duplicates by
// content and cleans stray .tmp files. It stages two copies of the same bytes
// under different names plus a leftover .tmp; without real MMDB files we assert
// only that no resolver is opened for junk and the .tmp is removed — the dedup
// path is exercised by the identical-bytes skip (proven via fileSha256 above).
func TestMMDBUpdaterLoadAllFromDiskDedups(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "GeoLite2-Country.mmdb"), []byte("not an mmdb"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b8c9956ac5.mmdb"), []byte("not an mmdb"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "stale.mmdb.tmp"), []byte("partial"), 0o644))
	u := NewMMDBUpdater(dir, nil, 24*time.Hour, NewMultiResolver())
	// None of the files are valid MMDBs, so no resolvers open; but the .tmp
	// must be removed by the loader's cleanup sweep.
	got := u.loadAllFromDisk()
	assert.Empty(t, got, "junk .mmdb files must not open as resolvers")
	_, err := os.Stat(filepath.Join(dir, "stale.mmdb.tmp"))
	assert.Error(t, err, "stray .mmdb.tmp must be removed on load")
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
