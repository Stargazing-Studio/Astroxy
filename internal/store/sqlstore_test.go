package store

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// sqliteTempDSN returns a fresh sqlite database path inside the test's temp
// directory. t.TempDir is unique per test so two tests never clash over the
// same file. A bare path is used (no "file:" URI) so the modernc.org/sqlite
// driver treats it as a plain file DSN and OpenSQLStore's ensureSQLiteParentDir
// creates the parent directory.
func sqliteTempDSN(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "test.db")
}

// tokenStoreProvider is the interface sqlStore implements to expose its
// TokenStore. Declared locally so tests do not need to import the concrete
// sqlStore type (the Store interface does not carry TokenStore).
type tokenStoreProvider interface {
	TokenStore() auth.TokenStore
}

// newSQLTokenStore opens a fresh sqlite store at a temp path, extracts its
// SQLTokenStore, and returns it together with the dbPath (so a test can
// simulate a restart by re-opening the same file via openSQLTokenStoreAt) and
// a close_ func that closes the underlying Store handle.
func newSQLTokenStore(t *testing.T) (ts *SQLTokenStore, dbPath string, close_ func()) {
	t.Helper()
	dbPath = filepath.Join(t.TempDir(), "tokens.db")
	st, err := OpenSQLStore(driverSQLite, dbPath)
	require.NoError(t, err)
	tsp, ok := st.(tokenStoreProvider)
	require.True(t, ok, "sqlStore must expose TokenStore()")
	ts, ok = tsp.TokenStore().(*SQLTokenStore)
	require.True(t, ok, "TokenStore() must return *SQLTokenStore")
	return ts, dbPath, func() { _ = st.Close() }
}

// openSQLTokenStoreAt re-opens an existing sqlite file (simulating a restart)
// and returns the SQLTokenStore backed by it. The sessions table created by
// OpenSQLStore is recreated idempotently, so previously persisted tokens are
// visible. The underlying Store handle is closed via t.Cleanup.
func openSQLTokenStoreAt(t *testing.T, dbPath string) *SQLTokenStore {
	t.Helper()
	st, err := OpenSQLStore(driverSQLite, dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tsp, ok := st.(tokenStoreProvider)
	require.True(t, ok, "sqlStore must expose TokenStore()")
	ts, ok := tsp.TokenStore().(*SQLTokenStore)
	require.True(t, ok, "TokenStore() must return *SQLTokenStore")
	return ts
}

// TestSQLStore_SQLite runs the shared Store suite against a sqlite-backed
// store. It is the regression guard for the full proxy CRUD + filter +
// save-update + delete surface on the SQL backend using the pure-Go modernc
// driver (no CGO, no external service).
func TestSQLStore_SQLite(t *testing.T) {
	s, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer s.Close()
	runStoreTests(t, s)
}

// TestSQLStore_SQLiteBackupRestore runs the Backup → wipe → Restore round-trip
// against a sqlite-backed store. It guards the JSON-snapshot path used by the
// SQL backend and ensures a backup produced on the same handle restores
// cleanly back into the live database.
func TestSQLStore_SQLiteBackupRestore(t *testing.T) {
	s, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer s.Close()
	runBackupRestoreTests(t, s)
}

// TestSQLStore_SQLiteSources runs Source CRUD against a sqlite-backed store.
// It is the SQL-backend counterpart to TestBoltStoreSources and guards the
// sources table upsert/scan/delete paths.
func TestSQLStore_SQLiteSources(t *testing.T) {
	s, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer s.Close()
	runSourceTests(t, s)
}

// TestSQLStore_DeleteStaleSkipsManual verifies DeleteStale on the SQL backend
// removes only expired non-manual proxies and retains manual ones even when
// their ExpiresAt is in the past. This guards the Go-side manual-source
// exemption layered on top of the expires_at pushdown.
func TestSQLStore_DeleteStaleSkipsManual(t *testing.T) {
	s, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	past := time.Now().Add(-time.Hour)

	manual := model.Proxy{
		ID:        model.ProxyID("10.0.0.1", 8080, "http"),
		Host:      "10.0.0.1",
		Port:      8080,
		Scheme:    "http",
		Source:    "manual",
		ExpiresAt: past,
	}
	other := model.Proxy{
		ID:        model.ProxyID("10.0.0.2", 8080, "http"),
		Host:      "10.0.0.2",
		Port:      8080,
		Scheme:    "http",
		Source:    "other",
		ExpiresAt: past,
	}
	require.NoError(t, s.BulkSave(ctx, []model.Proxy{manual, other}))

	removed, err := s.DeleteStale(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "only the non-manual expired proxy is removed")

	// Manual proxy is retained even though its ExpiresAt is in the past.
	got, err := s.Get(ctx, manual.ID)
	require.NoError(t, err)
	assert.Equal(t, manual.Host, got.Host, "manual proxy survives DeleteStale")

	// Non-manual proxy is gone.
	_, err = s.Get(ctx, other.ID)
	assert.ErrorIs(t, err, ErrNotFound, "non-manual expired proxy is deleted")
}

// TestSQLStore_DeleteStaleMixedTimezone verifies the UTC normalization fix for
// the sqlite expires_at column. sqlite (modernc.org/sqlite) stores time.Time as
// Go's String() form preserving the zone (e.g. "2030-01-01 12:00:00 +0000 UTC"
// vs "2030-01-01 20:00:00 +0800 CST") and string-compares the stored text, so a
// proxy stored in one zone and queried with a cutoff in another zone produces
// wrong results: a proxy expiring 7h in the FUTURE (stored UTC) is incorrectly
// selected for deletion by a +08:00 local cutoff, and a truly-expired proxy
// stored in +08 is missed by a UTC cutoff. This reproduces the mixed-zone
// scenario that arises in practice when a backup produced on a UTC server is
// restored into a +08 server (or the host TZ changes): the stored ExpiresAt
// values are UTC while the reaper's cutoff is local. Without UTC normalization
// the reaper deletes non-expired proxies (data loss) or leaves expired ones
// (reaper ineffective). With UTC normalization on both store and query sides
// the string compare agrees with the instant compare for all zones.
func TestSQLStore_DeleteStaleMixedTimezone(t *testing.T) {
	s, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	cst := time.FixedZone("CST", 8*3600)

	// nowUTC is the reaper's "now". The reaper runs in the server's local zone;
	// simulate a +08 server by using a CST cutoff.
	nowUTC := time.Date(2026, 8, 25, 10, 0, 0, 0, time.UTC)
	nowCST := nowUTC.In(cst) // same instant, +08 label

	// expiredCST: 08:00 UTC (== 16:00 +08). Instant < nowUTC → MUST be deleted.
	expiredCST := time.Date(2026, 8, 25, 16, 0, 0, 0, cst) // 08:00 UTC
	// futureUTC: 17:00 UTC. Instant > nowUTC → MUST survive (7h in the future).
	futureUTC := time.Date(2026, 8, 25, 17, 0, 0, 0, time.UTC)

	// Store one proxy with a +08 ExpiresAt and one with a UTC ExpiresAt, then
	// run DeleteStale with a +08 cutoff. This is the exact shape of a UTC
	// backup restored into a +08 server: stored values are mixed/UTC, the
	// reaper's cutoff is local.
	proxies := []model.Proxy{
		{
			ID:   model.ProxyID("10.0.0.1", 8080, "http"),
			Host: "10.0.0.1", Port: 8080, Scheme: "http", Source: "other",
			ExpiresAt: expiredCST,
		},
		{
			ID:   model.ProxyID("10.0.0.2", 8080, "http"),
			Host: "10.0.0.2", Port: 8080, Scheme: "http", Source: "other",
			ExpiresAt: futureUTC,
		},
	}
	require.NoError(t, s.BulkSave(ctx, proxies))

	removed, err := s.DeleteStale(ctx, nowCST)
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "only the truly-expired proxy is removed; the future one survives")

	// The expired proxy is gone.
	_, err = s.Get(ctx, proxies[0].ID)
	assert.ErrorIs(t, err, ErrNotFound, "expired (08:00 UTC < 10:00 UTC) proxy is deleted")

	// The future proxy survives — this is the data-loss the fix prevents.
	// Without UTC normalization, the +08 cutoff string-compares LESS than the
	// UTC 17:00 stored value and the proxy would be wrongly deleted.
	got, err := s.Get(ctx, proxies[1].ID)
	require.NoError(t, err, "future (17:00 UTC > 10:00 UTC) proxy must survive")
	assert.Equal(t, "10.0.0.2", got.Host)
}

// TestSQLStore_RestorePreservesExpiryAcrossTimezone verifies that a backup
// produced in one timezone and restored in another preserves the expiry
// semantics (the UTC normalization on the Restore write path). This is the
// restore-half of the mixed-zone scenario: a UTC snapshot restored into a +08
// server must still expire/reap correctly when the +08 reaper runs.
func TestSQLStore_RestorePreservesExpiryAcrossTimezone(t *testing.T) {
	src, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer src.Close()

	ctx := context.Background()
	cst := time.FixedZone("CST", 8*3600)
	nowUTC := time.Date(2026, 8, 25, 10, 0, 0, 0, time.UTC)

	// Seed one expired (in +08 representation) and one future (in UTC) proxy.
	// They are stored UTC-normalized regardless of input zone.
	require.NoError(t, src.BulkSave(ctx, []model.Proxy{
		{
			ID: model.ProxyID("10.0.0.1", 8080, "http"), Host: "10.0.0.1", Port: 8080,
			Scheme: "http", Source: "other",
			ExpiresAt: time.Date(2026, 8, 25, 16, 0, 0, 0, cst), // 08:00 UTC, expired
		},
		{
			ID: model.ProxyID("10.0.0.2", 8080, "http"), Host: "10.0.0.2", Port: 8080,
			Scheme: "http", Source: "other",
			ExpiresAt: time.Date(2026, 8, 25, 17, 0, 0, 0, time.UTC), // 17:00 UTC, future
		},
	}))

	var buf bytes.Buffer
	require.NoError(t, src.Backup(ctx, &buf))

	// Restore into a fresh store. The Restore write path UTC-normalizes the
	// expires_at column, so the restored values behave identically to a
	// fresh save.
	dst, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer dst.Close()
	require.NoError(t, dst.Restore(ctx, bytes.NewReader(buf.Bytes())))

	// Run the reaper with a +08 cutoff (as a +08 server would). The expired
	// proxy is reaped; the future one survives.
	removed, err := dst.DeleteStale(ctx, nowUTC.In(cst))
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "restored expired proxy is reaped; future proxy survives")
	expiredID := model.ProxyID("10.0.0.1", 8080, "http")
	futureID := model.ProxyID("10.0.0.2", 8080, "http")
	_, err = dst.Get(ctx, expiredID)
	assert.ErrorIs(t, err, ErrNotFound, "expired proxy gone after restore+reap")
	got, err := dst.Get(ctx, futureID)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.2", got.Host, "future proxy survives restore+reap")
}

// TestSQLStore_EnsureSQLiteParentDirError verifies ensureSQLiteParentDir
// returns a wrapped error when os.MkdirAll fails, rather than silently
// swallowing it. This guards the error-surfacing fix without relying on
// platform-specific file permissions (Windows ignores 0o555): the mkdir is
// forced to fail by pointing at a path whose parent collides with an existing
// file.
func TestSQLStore_EnsureSQLiteParentDirError(t *testing.T) {
	// Create a regular file; asking MkdirAll to create a directory whose name
	// collides with this file fails with "not a directory" on every platform.
	root := t.TempDir()
	fileAsDir := filepath.Join(root, "not-a-dir")
	require.NoError(t, os.WriteFile(fileAsDir, []byte("x"), 0o644))

	// A DSN whose parent is the file above cannot have its parent dir created.
	dsn := filepath.Join(fileAsDir, "child", "test.db")
	err := ensureSQLiteParentDir(dsn)
	require.Error(t, err, "mkdir colliding with an existing file must error")
	assert.ErrorContains(t, err, "sqlite parent dir", "error must be wrapped with context")
}

// TestSQLStore_EnsureSQLiteParentDirNoop verifies ensureSQLiteParentDir returns
// nil for DSNs that have no backing file path (memory shapes) and for a bare
// file whose parent already exists — the happy path must not error. Memory
// DSNs must create nothing.
func TestSQLStore_EnsureSQLiteParentDirNoop(t *testing.T) {
	assert.NoError(t, ensureSQLiteParentDir(""))
	assert.NoError(t, ensureSQLiteParentDir(":memory:"))
	for _, dsn := range []string{"file::memory:", "file::memory:?cache=shared"} {
		assert.NoError(t, ensureSQLiteParentDir(dsn), "memory URI %q must be a no-op", dsn)
	}

	// Bare path under an existing dir: no error.
	dir := t.TempDir()
	assert.NoError(t, ensureSQLiteParentDir(filepath.Join(dir, "subdir", "test.db")))
	// subdir was created.
	info, err := os.Stat(filepath.Join(dir, "subdir"))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

// TestSQLStore_EnsureSQLiteParentDirFileURI is the regression guard for the
// file:-URI branch of ensureSQLiteParentDir: the README-recommended sqlite DSN
// IS a file: URI (`file:data/astroxy-sqlite.db?_pragma=journal_mode(WAL)`), and
// the old code skipped parent-dir creation for every file:-prefixed DSN, so a
// fresh checkout (no data/ dir) failed db.Ping with an opaque "unable to open
// database file". The fix strips the scheme + query and MkdirAll's the parent,
// exactly like the bare-path branch, while memory URIs stay a no-op.
func TestSQLStore_EnsureSQLiteParentDirFileURI(t *testing.T) {
	t.Run("nested missing parents are created", func(t *testing.T) {
		root := t.TempDir()
		dsn := "file:" + filepath.ToSlash(filepath.Join(root, "nested", "deep", "test.db")) +
			"?_pragma=journal_mode(WAL)"
		require.NoError(t, ensureSQLiteParentDir(dsn))
		info, err := os.Stat(filepath.Join(root, "nested", "deep"))
		require.NoError(t, err)
		assert.True(t, info.IsDir(), "file: URI parent dirs must be created")
	})

	t.Run("absolute path under temp dir works", func(t *testing.T) {
		root := t.TempDir()
		dsn := "file:" + filepath.ToSlash(filepath.Join(root, "abs", "x.db"))
		require.NoError(t, ensureSQLiteParentDir(dsn))
		info, err := os.Stat(filepath.Join(root, "abs"))
		require.NoError(t, err)
		assert.True(t, info.IsDir())
	})

	t.Run("memory URIs are a no-op", func(t *testing.T) {
		assert.NoError(t, ensureSQLiteParentDir("file::memory:"))
		assert.NoError(t, ensureSQLiteParentDir("file::memory:?cache=shared"))
	})
}

// TestSQLStore_SQLiteFileURICreatesParents is the end-to-end version of the
// file:-URI fix: OpenSQLStore with the exact README-recommended DSN shape (a
// file: URI whose parent directories do not exist yet) must open cleanly and
// serve reads/writes, not fail db.Ping with "unable to open database file".
func TestSQLStore_SQLiteFileURICreatesParents(t *testing.T) {
	dsn := "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "fresh", "astroxy-sqlite.db")) +
		"?_pragma=journal_mode(WAL)"
	s, err := OpenSQLStore(driverSQLite, dsn)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	proxies := sampleProxies()[:1]
	require.NoError(t, s.BulkSave(ctx, proxies))
	got, err := s.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Len(t, got, 1, "store behind a freshly-created file: URI parent is usable")
}

// TestEnsureMySQLParseTime verifies the store-layer mysql DSN normalization:
// parseTime=true is injected when missing, a DSN already carrying it (any
// value) is untouched, existing query params are preserved with the append
// landing after them exactly once, non-mysql drivers are returned verbatim,
// and an empty DSN is left for Validate to reject upstream.
func TestEnsureMySQLParseTime(t *testing.T) {
	cases := []struct {
		name   string
		driver string
		dsn    string
		want   string // expected output; "" means unchanged input
	}{
		{"injects when missing", "mysql", "u:p@tcp(h:3306)/db", "u:p@tcp(h:3306)/db?parseTime=true"},
		{"preserves existing parseTime", "mysql", "u:p@tcp(h:3306)/db?loc=Local&parseTime=true", ""},
		{"preserves parseTime=false", "mysql", "u:p@tcp(h:3306)/db?parseTime=false", ""},
		{
			"appends alongside existing params exactly once",
			"mysql",
			"u:p@tcp(h:3306)/db?loc=Local",
			"u:p@tcp(h:3306)/db?loc=Local&parseTime=true",
		},
		{"postgres untouched", "postgres", "postgres://u:p@h:5432/db", ""},
		{"sqlite untouched", "sqlite", "data/astroxy.db", ""},
		{"empty mysql DSN untouched", "mysql", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == "" {
				want = tc.dsn
			}
			got := ensureMySQLParseTime(tc.driver, tc.dsn)
			assert.Equal(t, want, got)
			if tc.driver == "mysql" && tc.dsn != "" {
				assert.Equal(t, 1, strings.Count(got, "parseTime"), "parseTime must appear exactly once")
			}
		})
	}
}

// TestEnsureSQLitePragmas verifies the sqlite DSN normalization behind the
// per-connection PRAGMA fix: WAL + busy_timeout are injected in modernc's
// _pragma= DSN form (a db.Exec'd PRAGMA lands on one pooled connection only),
// for BOTH accepted DSN shapes (bare path — modernc accepts query parameters
// there too — and file: URI), an existing query string is preserved with the
// append landing after it exactly once, a user-configured _pragma for the same
// setting is respected rather than shadowed or duplicated, unrelated pragmas
// do not suppress injection, and an empty DSN is left untouched.
func TestEnsureSQLitePragmas(t *testing.T) {
	const walAndBusy = "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	cases := []struct {
		name string
		dsn  string
		want string // expected output; "" means unchanged input
	}{
		{"empty dsn untouched", "", ""},
		{"bare path gets ? separator", "data/astroxy.db", "data/astroxy.db" + walAndBusy},
		{"file: uri without query gets ? separator", "file:data/astroxy.db", "file:data/astroxy.db" + walAndBusy},
		{
			"appends alongside existing params exactly once",
			"file:data/astroxy.db?mode=ro",
			"file:data/astroxy.db?mode=ro&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)",
		},
		{
			// The README-recommended shape already carries journal_mode.
			"existing journal_mode wins; only busy_timeout appended",
			"file:data/astroxy-sqlite.db?_pragma=journal_mode(WAL)",
			"file:data/astroxy-sqlite.db?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)",
		},
		{
			// Missing pragmas are appended in sqliteDSNPragmas order, after
			// whatever the DSN already carries.
			"existing busy_timeout wins; only WAL appended",
			"data/x.db?_pragma=busy_timeout(30000)",
			"data/x.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)",
		},
		{
			"no double append when both present",
			"file:data/x.db?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)",
			"",
		},
		{
			"unrelated pragma does not suppress injection",
			"file:data/x.db?_pragma=foreign_keys(1)",
			"file:data/x.db?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == "" {
				want = tc.dsn
			}
			got := ensureSQLitePragmas(tc.dsn)
			assert.Equal(t, want, got)
			if tc.dsn != "" {
				// Each default pragma must survive at least once in some form
				// (either ours or the caller-configured equivalent).
				assert.Contains(t, got, "journal_mode(")
				assert.Contains(t, got, "busy_timeout(")
			}
		})
	}

	t.Run("trailing question mark does not double the separator", func(t *testing.T) {
		assert.Equal(t, "data/x.db"+walAndBusy, ensureSQLitePragmas("data/x.db?"))
	})
}

// TestSQLStore_SQLiteRespectsConfiguredBusyTimeout is the end-to-end guard for
// ensureSQLitePragmas' "caller-configured pragma wins" behavior: OpenSQLStore on
// a file: URI that already carries a custom busy_timeout must still open
// cleanly (the augmented DSN remains valid for modernc.org/sqlite) and serve
// reads/writes.
func TestSQLStore_SQLiteRespectsConfiguredBusyTimeout(t *testing.T) {
	dsn := "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "tuned.db")) +
		"?_pragma=busy_timeout(2000)"
	s, err := OpenSQLStore(driverSQLite, dsn)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.BulkSave(ctx, sampleProxies()[:1]))
	got, err := s.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Len(t, got, 1, "store behind a caller-tuned busy_timeout DSN is usable")
}

// TestSQLStoreBackupMatchesMemFormat proves SQL→mem cross-backend backup
// portability: a backup produced by the SQL backend restores cleanly into a
// memStore, because memStore.Restore ignores the extra sessions field carried
// by sqlSnapshot. This guards the isomorphic snapshot shape shared by the two
// backends.
func TestSQLStoreBackupMatchesMemFormat(t *testing.T) {
	s, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.BulkSave(ctx, sampleProxies()))

	src := sampleSources()[0]
	require.NoError(t, s.SaveSource(ctx, src))

	user := User{
		ID:       "u1",
		Username: "admin",
		Role:     RoleAdmin,
	}
	require.NoError(t, s.SaveUser(ctx, user))

	var buf bytes.Buffer
	require.NoError(t, s.Backup(ctx, &buf))
	require.NotEmpty(t, buf.Bytes())

	dst := NewMemStore()
	require.NoError(t, dst.Restore(ctx, bytes.NewReader(buf.Bytes())))

	all, err := dst.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Len(t, all, 3, "proxies restored into mem store")

	gotSrcs, err := dst.ListSources(ctx)
	require.NoError(t, err)
	assert.Len(t, gotSrcs, 1, "source restored into mem store")

	gotUser, err := dst.GetUser(ctx, user.ID)
	require.NoError(t, err)
	assert.Equal(t, user.Username, gotUser.Username, "user restored into mem store")
}

// TestSQLTokenStorePersistsAcrossRestart is the regression guard for session
// persistence across restarts on the SQL backend: a token saved before the db
// is closed must still be present (with the correct expiry) after the db is
// re-opened from the same file. Before the SQLTokenStore existed, a restart
// dropped every live session and forced re-login.
func TestSQLTokenStorePersistsAcrossRestart(t *testing.T) {
	ts, dbPath, close_ := newSQLTokenStore(t)

	const tok = "session-abc"
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	require.NoError(t, ts.Save(tok, exp))
	got, ok := ts.Lookup(tok)
	require.True(t, ok, "token present before restart")
	assert.True(t, got.Equal(exp), "expiry round-trips before restart: %s != %s", got, exp)

	_, ok = ts.Lookup("never-saved")
	assert.False(t, ok, "unsaved token absent before restart")

	close_()
	ts2 := openSQLTokenStoreAt(t, dbPath)

	got, ok = ts2.Lookup(tok)
	require.True(t, ok, "token survives restart")
	assert.True(t, got.Equal(exp), "expiry survives restart: %s != %s", got, exp)
	_, ok = ts2.Lookup("never-saved")
	assert.False(t, ok, "unsaved token still absent after restart")
}

// TestSQLTokenStoreSessionPersistsAcrossRestart verifies the SessionStore
// (RBAC) path on the SQL backend: a full session (identity + expiry) saved
// before a restart is fully reconstructed after the db is re-opened, so the
// live token keeps its username + role and the user is not silently
// downgraded to the bootstrap admin.
func TestSQLTokenStoreSessionPersistsAcrossRestart(t *testing.T) {
	ts, dbPath, close_ := newSQLTokenStore(t)

	const tok = "rbac-session"
	info := auth.SessionInfo{
		Expiry:   time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second),
		Username: "alice",
		Role:     "operator",
	}
	require.NoError(t, ts.SaveSession(tok, info))
	got, ok := ts.LookupSession(tok)
	require.True(t, ok, "session present before restart")
	assert.Equal(t, info, got, "full session round-trips before restart")

	close_()
	ts2 := openSQLTokenStoreAt(t, dbPath)

	got, ok = ts2.LookupSession(tok)
	require.True(t, ok, "session survives restart")
	assert.Equal(t, info.Username, got.Username, "username survives restart")
	assert.Equal(t, info.Role, got.Role, "role survives restart")
	assert.True(t, got.Expiry.Equal(info.Expiry), "expiry survives restart")
}

// TestSQLTokenStoreDeleteAndDeleteAll verifies per-token and bulk deletion
// both clear the sessions table on the SQL backend, and that the deletions
// themselves persist across a restart (a deleted token does not resurrect).
func TestSQLTokenStoreDeleteAndDeleteAll(t *testing.T) {
	ts, dbPath, close_ := newSQLTokenStore(t)

	exp := time.Now().Add(time.Hour)
	require.NoError(t, ts.Save("keep", exp))
	require.NoError(t, ts.Save("drop", exp))

	require.NoError(t, ts.Delete("drop"))
	_, ok := ts.Lookup("drop")
	assert.False(t, ok, "deleted token absent")
	_, ok = ts.Lookup("keep")
	assert.True(t, ok, "unrelated token still present")

	require.NoError(t, ts.DeleteAll())
	_, ok = ts.Lookup("keep")
	assert.False(t, ok, "DeleteAll cleared the table")

	close_()
	ts2 := openSQLTokenStoreAt(t, dbPath)
	_, ok = ts2.Lookup("keep")
	assert.False(t, ok, "deleted token stays gone after restart")
	_, ok = ts2.Lookup("drop")
	assert.False(t, ok, "deleted token stays gone after restart")
}

// TestSQLTokenStoreNilDBGuarded verifies a nil underlying db (misconfiguration
// — e.g. NewSQLTokenStore(nil, "sqlite")) surfaces the documented sentinel
// error rather than panicking, and that Lookups return false rather than
// crashing.
func TestSQLTokenStoreNilDBGuarded(t *testing.T) {
	ts := NewSQLTokenStore(nil, driverSQLite)
	assert.ErrorIs(t, ts.Save("x", time.Now()), ErrTokenStoreUnsupported)
	_, ok := ts.Lookup("x")
	assert.False(t, ok)
	assert.ErrorIs(t, ts.Delete("x"), ErrTokenStoreUnsupported)
	assert.ErrorIs(t, ts.DeleteAll(), ErrTokenStoreUnsupported)
	assert.ErrorIs(t, ts.SaveSession("x", auth.SessionInfo{}), ErrTokenStoreUnsupported)
	_, ok = ts.LookupSession("x")
	assert.False(t, ok)
}

// TestSQLStore_MySQL runs the shared Store suite against a MySQL backend when
// the ASTROXY_TEST_MYSQL_DSN env var is set. It is gated so the normal test
// run does not require a live MySQL instance; the sqlite suite already covers
// the shared code paths. This proves the mysql driver path compiles and runs.
func TestSQLStore_MySQL(t *testing.T) {
	dsn := os.Getenv("ASTROXY_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set ASTROXY_TEST_MYSQL_DSN to run mysql integration")
	}
	s, err := OpenSQLStore(driverMySQL, dsn)
	require.NoError(t, err)
	defer s.Close()
	runStoreTests(t, s)
}

// TestSQLStore_Postgres runs the shared Store suite against a PostgreSQL
// backend when the ASTROXY_TEST_PG_DSN env var is set. It is gated so the
// normal test run does not require a live Postgres instance; the sqlite suite
// already covers the shared code paths. This proves the postgres driver path
// compiles and runs.
func TestSQLStore_Postgres(t *testing.T) {
	dsn := os.Getenv("ASTROXY_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set ASTROXY_TEST_PG_DSN to run postgres integration")
	}
	s, err := OpenSQLStore(driverPostgres, dsn)
	require.NoError(t, err)
	defer s.Close()
	runStoreTests(t, s)
}
