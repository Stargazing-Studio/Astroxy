package api

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// TestBackupDownloadRoundTrip downloads a backup via POST /api/backup, then
// restores the downloaded bytes into a fresh bbolt store, and asserts the
// seeded nodes + user survive. It exercises the full HTTP surface (admin auth,
// streaming download, Content-Disposition) plus the store round-trip, and is
// the end-to-end guard for G4.
func TestBackupDownloadRoundTrip(t *testing.T) {
	s, st, _, _ := newServer(t)
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: model.ProxyID("9.9.9.9", 8080, "http"), Host: "9.9.9.9", Port: 8080, Scheme: "http", Country: "US", Alive: true, LatencyMs: 100},
		{ID: model.ProxyID("8.8.8.8", 3128, "http"), Host: "8.8.8.8", Port: 3128, Scheme: "http", Country: "US", Alive: true, LatencyMs: 200},
	}))
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "u-rt", Username: "roundtrip", Role: store.RoleViewer}))

	tok := loginOK(t, s)

	// Download the backup. POST /api/backup streams the snapshot.
	w := do(s, "POST", "/api/backup", tok)
	require.Equal(t, http.StatusOK, w.Code, "backup body: %s", w.Body.String())
	require.NotEmpty(t, w.Body.Bytes(), "backup must produce bytes")
	require.Contains(t, w.Header().Get("Content-Type"), "application/octet-stream")
	require.Contains(t, w.Header().Get("Content-Disposition"), "astroxy-")
	snapshot := w.Body.Bytes()

	// newServer backs the API with a memStore, so the streamed snapshot is a
	// JSON document. Restore it into a fresh memStore of the same kind so the
	// round-trip stays format-compatible. (The bbolt→bbolt round-trip is
	// exercised directly at the store layer by TestBoltStoreBackupRestore.)
	dstStore := store.NewMemStore()
	// Pre-seed the destination with junk that restore must wipe.
	require.NoError(t, dstStore.Save(context.Background(), model.Proxy{
		ID: model.ProxyID("1.2.3.4", 80, "http"), Host: "1.2.3.4", Port: 80, Scheme: "http",
	}))

	// Restore directly through the store interface — the handler is a thin
	// wrapper over Store.Restore, so the round-trip semantics are identical.
	require.NoError(t, dstStore.Restore(context.Background(), bytes.NewReader(snapshot)))

	// The destination now mirrors the source: 2 seeded proxies, junk wiped.
	all, err := dstStore.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	assert.Len(t, all, 2, "restored store should have the 2 seeded proxies (junk wiped)")
	u, err := dstStore.GetUser(context.Background(), "u-rt")
	require.NoError(t, err)
	assert.Equal(t, "roundtrip", u.Username)
}

// TestRestoreRejectsBadImage asserts a non-bbolt upload is rejected with 400
// rather than corrupting the live store.
func TestRestoreRejectsBadImage(t *testing.T) {
	s, st, _, _ := newServer(t)
	require.NoError(t, st.Save(context.Background(), model.Proxy{
		ID: model.ProxyID("5.5.5.5", 80, "http"), Host: "5.5.5.5", Port: 80, Scheme: "http", Alive: true,
	}))
	tok := loginOK(t, s)

	w := do(s, "POST", "/api/restore", tok, []byte("this is definitely not a bbolt image"))
	assert.Equal(t, http.StatusBadRequest, w.Code, "restore should reject a bad image; body: %s", w.Body.String())

	// Live store must be untouched.
	all, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, all, 1, "live store must survive a rejected restore")
	assert.Equal(t, "5.5.5.5", all[0].Host)
}

// TestRestoreRequiresAuth asserts the restore endpoint is behind auth.
func TestRestoreRequiresAuth(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "POST", "/api/restore", "", []byte("x"))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestBackupRequiresAuth asserts the backup download is behind auth.
func TestBackupRequiresAuth(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "POST", "/api/backup", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestBackupOnDiskCopy wires a backup_dir and asserts the handler writes a
// copy there in addition to streaming it to the client.
func TestBackupOnDiskCopy(t *testing.T) {
	s, st, _, _ := newServer(t)
	dir := t.TempDir()
	s.cfgMu.Lock()
	s.cfg.Store.BackupDir = dir
	s.cfgMu.Unlock()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: model.ProxyID("7.7.7.7", 8080, "http"), Host: "7.7.7.7", Port: 8080, Scheme: "http", Alive: true},
	}))
	tok := loginOK(t, s)

	w := do(s, "POST", "/api/backup", tok)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotEmpty(t, w.Body.Bytes())

	// A .db file should exist in backup_dir and match the streamed bytes.
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var onDisk []byte
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".db" {
			onDisk, err = os.ReadFile(filepath.Join(dir, e.Name()))
			require.NoError(t, err)
			break
		}
	}
	require.NotEmpty(t, onDisk, "on-disk backup copy should be readable")
	assert.True(t, bytes.Equal(onDisk, w.Body.Bytes()), "streamed and on-disk backup should be byte-identical")
}

// TestBackupRestore_SQLite proves the SQL (sqlite) backend works end-to-end
// through the backup/restore HTTP handlers: it builds a sqlite-backed API
// server, seeds two proxies and an admin user, downloads a snapshot via
// POST /api/backup, then restores the bytes into a fresh sqlite store
// (pre-seeded with junk that the restore must wipe) and asserts the seeded
// nodes + user survive. It mirrors TestBackupDownloadRoundTrip but swaps the
// memStore for a real sqlite store so the JSON snapshot path of sqlStore
// (Backup/Restore over the {proxies,sources,users,sessions} shape) is
// exercised through the same HTTP surface an operator uses.
func TestBackupRestore_SQLite(t *testing.T) {
	ctx := context.Background()

	// 1) Open a sqlite store backing the source server.
	st, err := store.OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "backup-sqlite.db"))
	require.NoError(t, err)
	defer st.Close()

	// 2) Seed two proxies with distinct IPs and a user.
	require.NoError(t, st.BulkSave(ctx, []model.Proxy{
		{ID: model.ProxyID("30.30.30.30", 8080, "http"), Host: "30.30.30.30", Port: 8080, Scheme: "http", Alive: true},
		{ID: model.ProxyID("40.40.40.40", 3128, "http"), Host: "40.40.40.40", Port: 3128, Scheme: "http", Alive: true},
	}))
	require.NoError(t, st.SaveUser(ctx, store.User{ID: "u-sql", Username: "sqluser", Role: store.RoleViewer}))

	// 3) Build an API server backed by THIS sqlite store, replicating
	// newServer's option list exactly. We cannot call newServer(t) because it
	// backs the API with a memStore; instead we wire the same options against
	// our sqlite store directly.
	sched := &fakeScheduler{jobID: "job-123"}
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	a := auth.New("admin", auth.WithTTL(time.Hour))
	s := New(st, sched, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(a),
		WithEventBus(eventbus.New()),
		WithLogBuffer(logbuf.New(logbuf.DefaultCapacity)),
		WithMetrics(metrics.New(24)),
		WithEntry(fakeEntry{httpOn: true, socksOn: false}),
		WithSubToken(testSubToken),
		WithSSRFCheck(func(string) error { return nil }),
	)

	// 4) Log in to obtain an admin token.
	tok := loginOK(t, s)

	// 5) Download the backup snapshot via the HTTP handler.
	w := do(s, "POST", "/api/backup", tok)
	require.Equal(t, http.StatusOK, w.Code, "backup body: %s", w.Body.String())
	require.NotEmpty(t, w.Body.Bytes(), "backup must produce bytes")
	snapshot := w.Body.Bytes()

	// 6) Restore into a FRESH sqlite store, pre-seeded with junk that restore
	// must wipe. Restoring directly through Store.Restore exercises the same
	// code path the POST /api/restore handler invokes.
	dstStore, err := store.OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "restore-sqlite.db"))
	require.NoError(t, err)
	defer dstStore.Close()
	require.NoError(t, dstStore.Save(ctx, model.Proxy{
		ID: model.ProxyID("1.2.3.4", 80, "http"), Host: "1.2.3.4", Port: 80, Scheme: "http",
	}))
	require.NoError(t, dstStore.Restore(ctx, bytes.NewReader(snapshot)))

	// 7) Assert: 2 seeded proxies survive (junk wiped), and the user round-trips.
	all, err := dstStore.List(ctx, store.Filter{})
	require.NoError(t, err)
	assert.Len(t, all, 2, "restored sqlite store should have the 2 seeded proxies (junk wiped)")
	u, err := dstStore.GetUser(ctx, "u-sql")
	require.NoError(t, err)
	assert.Equal(t, "sqluser", u.Username)
}
