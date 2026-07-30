package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/proxypool/proxypool/internal/model"
)

// sampleProxies returns a small mixed set used by both store test suites.
func sampleProxies() []model.Proxy {
	return []model.Proxy{
		{ID: model.ProxyID("1.1.1.1", 8080, "http"), Host: "1.1.1.1", Port: 8080, Scheme: "http", Country: "US", Alive: true, LatencyMs: 100},
		{ID: model.ProxyID("2.2.2.2", 3128, "http"), Host: "2.2.2.2", Port: 3128, Scheme: "http", Country: "CN", Alive: false, LatencyMs: 0},
		{ID: model.ProxyID("3.3.3.3", 1080, "socks5"), Host: "3.3.3.3", Port: 1080, Scheme: "socks5", Country: "US", Alive: true, LatencyMs: 800},
	}
}

// runStoreTests exercises every Store method against an arbitrary Store.
func runStoreTests(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	ps := sampleProxies()
	require.NoError(t, s.BulkSave(ctx, ps))

	// Get
	got, err := s.Get(ctx, ps[0].ID)
	require.NoError(t, err)
	assert.Equal(t, ps[0].Host, got.Host)

	// Get miss
	_, err = s.Get(ctx, "nope")
	assert.ErrorIs(t, err, ErrNotFound)

	// List all
	all, err := s.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Len(t, all, 3)

	// Filter by country
	us, err := s.List(ctx, Filter{Country: "US"})
	require.NoError(t, err)
	assert.Len(t, us, 2)

	// Filter by scheme
	socks, err := s.List(ctx, Filter{Scheme: "socks5"})
	require.NoError(t, err)
	assert.Len(t, socks, 1)

	// Filter by alive
	alive := true
	live, err := s.List(ctx, Filter{Alive: &alive})
	require.NoError(t, err)
	assert.Len(t, live, 2)

	// Filter by tier
	fast, err := s.List(ctx, Filter{Tier: model.TierUltraFast})
	require.NoError(t, err)
	assert.Len(t, fast, 1)
	assert.Equal(t, "1.1.1.1", fast[0].Host)

	// Save update
	updated := ps[0]
	updated.LatencyMs = 500
	require.NoError(t, s.Save(ctx, updated))
	got, err = s.Get(ctx, updated.ID)
	require.NoError(t, err)
	assert.Equal(t, 500, got.LatencyMs)

	// Delete
	require.NoError(t, s.Delete(ctx, ps[1].ID))
	all, err = s.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Len(t, all, 2)

	// Empty ID rejected
	assert.Error(t, s.Save(ctx, model.Proxy{ID: ""}))
}

// TestMemStore runs the shared suite against the in-memory store.
func TestMemStore(t *testing.T) {
	runStoreTests(t, NewMemStore())
}

// TestBoltStore runs the shared suite against the bbolt store in a temp file.
func TestBoltStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := NewBoltStore(path)
	require.NoError(t, err)
	defer s.Close()
	runStoreTests(t, s)
}

// TestBoltStoreCreatesParentDir verifies NewBoltStore creates the parent
// directory of the configured path when it does not yet exist.
func TestBoltStoreCreatesParentDir(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested", "deeper")
	path := filepath.Join(nested, "proxypool.db")

	// Sanity: the nested dir must not exist beforehand.
	_, err := os.Stat(nested)
	require.True(t, os.IsNotExist(err))

	s, err := NewBoltStore(path)
	require.NoError(t, err)
	defer s.Close()

	_, err = os.Stat(nested)
	assert.NoError(t, err)
	assert.FileExists(t, path)
}
