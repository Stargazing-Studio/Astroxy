package store

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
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

// runBackupRestoreTests exercises Backup → Restore round-trip parity against
// an arbitrary Store, after seeding it with proxies + sources + a user.
func runBackupRestoreTests(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()

	// Seed: a couple of proxies, a source, and a user so all four buckets/maps
	// carry data that must survive the round-trip.
	ps := sampleProxies()
	srcs := sampleSources()
	require.NoError(t, s.BulkSave(ctx, ps))
	for _, src := range srcs {
		require.NoError(t, s.SaveSource(ctx, src))
	}
	require.NoError(t, s.SaveUser(ctx, User{
		ID:       "u1",
		Username: "admin",
		Role:     RoleAdmin,
	}))

	// Snapshot.
	var buf bytes.Buffer
	require.NoError(t, s.Backup(ctx, &buf))
	require.NotEmpty(t, buf.Bytes(), "backup must produce bytes")

	// Mutate the live store: delete everything so it is visibly empty before
	// restore. IDs come from the seeded records (ProxyID is a hash, so we use
	// the computed ID rather than a literal string).
	for _, p := range ps {
		require.NoError(t, s.Delete(ctx, p.ID))
	}
	require.NoError(t, s.DeleteSource(ctx, srcs[0].ID))
	require.NoError(t, s.DeleteSource(ctx, srcs[1].ID))
	require.NoError(t, s.DeleteUser(ctx, "u1"))
	all, err := s.List(ctx, Filter{})
	require.NoError(t, err)
	require.Empty(t, all)
	gotSrcs, err := s.ListSources(ctx)
	require.NoError(t, err)
	require.Empty(t, gotSrcs)
	users, err := s.ListUsers(ctx)
	require.NoError(t, err)
	require.Empty(t, users)

	// Restore from the snapshot.
	require.NoError(t, s.Restore(ctx, bytes.NewReader(buf.Bytes())))

	// The live handle is the same; data must match the pre-snapshot state.
	all, err = s.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Len(t, all, 3, "proxies restored")
	gotSrcs, err = s.ListSources(ctx)
	require.NoError(t, err)
	assert.Len(t, gotSrcs, 2, "sources restored")
	users, err = s.ListUsers(ctx)
	require.NoError(t, err)
	require.Len(t, users, 1, "user restored")
	if assert.Len(t, users, 1) {
		assert.Equal(t, "admin", users[0].Username)
	}
}

// TestMemStore runs the shared suite against the in-memory store.
func TestMemStore(t *testing.T) {
	runStoreTests(t, NewMemStore())
}

// TestMemStoreBackupRestore runs the Backup/Restore round-trip against the
// in-memory store.
func TestMemStoreBackupRestore(t *testing.T) {
	runBackupRestoreTests(t, NewMemStore())
}

// TestBoltStore runs the shared suite against the bbolt store in a temp file.
func TestBoltStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := OpenBoltStore(path)
	require.NoError(t, err)
	defer s.Close()
	runStoreTests(t, s)
}

// TestBoltStoreBackupRestore runs the Backup/Restore round-trip against the
// bbolt store. It is the regression guard for the in-place rebuild path: the
// live *bbolt.DB handle stays open across restore.
func TestBoltStoreBackupRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restore.db")
	s, err := OpenBoltStore(path)
	require.NoError(t, err)
	defer s.Close()
	runBackupRestoreTests(t, s)
}

// TestBoltStoreCreatesParentDir verifies OpenBoltStore creates the parent
// directory of the configured path when it does not yet exist.
func TestBoltStoreCreatesParentDir(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested", "deeper")
	path := filepath.Join(nested, "astroxy.db")

	// Sanity: the nested dir must not exist beforehand.
	_, err := os.Stat(nested)
	require.True(t, os.IsNotExist(err))

	s, err := OpenBoltStore(path)
	require.NoError(t, err)
	defer s.Close()

	_, err = os.Stat(nested)
	assert.NoError(t, err)
	assert.FileExists(t, path)
}

// sampleSources returns a small set of Source records.
func sampleSources() []Source {
	return []Source{
		{ID: SourceID("free", "https://x/list"), Name: "free", URL: "https://x/list", Type: "list", Format: "auto", Enabled: true, RefreshInterval: "6h", NodeCount: 3, Quality: "good"},
		{ID: SourceID("clash", "https://x/c.yaml"), Name: "clash", URL: "https://x/c.yaml", Type: "clash", Format: "clash", Enabled: false, Quality: "fair"},
	}
}

// runSourceTests exercises Source CRUD against an arbitrary Store.
func runSourceTests(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	srcs := sampleSources()
	for _, src := range srcs {
		require.NoError(t, s.SaveSource(ctx, src))
	}

	// Get.
	got, err := s.GetSource(ctx, srcs[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "free", got.Name)

	// Get miss.
	_, err = s.GetSource(ctx, "nope")
	assert.ErrorIs(t, err, ErrSourceNotFound)

	// List.
	all, err := s.ListSources(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 2)

	// Update.
	upd := srcs[0]
	upd.NodeCount = 42
	upd.LastError = "boom"
	require.NoError(t, s.SaveSource(ctx, upd))
	got, err = s.GetSource(ctx, upd.ID)
	require.NoError(t, err)
	assert.Equal(t, 42, got.NodeCount)
	assert.Equal(t, "boom", got.LastError)

	// Delete.
	require.NoError(t, s.DeleteSource(ctx, srcs[1].ID))
	all, err = s.ListSources(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1)

	// Empty ID rejected.
	assert.Error(t, s.SaveSource(ctx, Source{}))
}

// TestMemStoreSources runs Source CRUD against the in-memory store.
func TestMemStoreSources(t *testing.T) {
	runSourceTests(t, NewMemStore())
}

// TestBoltStoreSources runs Source CRUD against the bbolt store.
func TestBoltStoreSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "src.db")
	s, err := OpenBoltStore(path)
	require.NoError(t, err)
	defer s.Close()
	runSourceTests(t, s)
}

// TestSourceID verifies determinism + case handling.
func TestSourceID(t *testing.T) {
	a := SourceID("free", "https://x")
	b := SourceID("Free", "https://x")
	assert.Equal(t, a, b, "name case should be normalized")
	assert.NotEqual(t, a, SourceID("free", "https://y"))
}
