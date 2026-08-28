package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
)

// newBoltTokenStore opens a fresh bbolt store at a temp path and wraps it as a
// BoltTokenStore. The returned close func closes the underlying db handle so a
// test can simulate a process restart by closing and re-opening the same file.
func newBoltTokenStore(t *testing.T) (s *BoltTokenStore, dbPath string, close_ func()) {
	t.Helper()
	dbPath = filepath.Join(t.TempDir(), "tokens.db")
	st, err := OpenBoltStore(dbPath)
	require.NoError(t, err)
	bdb := st.(*bboltStore).DB()
	ts := NewBoltTokenStore(bdb)
	return ts, dbPath, func() { _ = bdb.Close() }
}

// openBoltTokenStoreAt re-opens an existing bbolt file (simulating a restart)
// and returns the BoltTokenStore backed by it. The sessions bucket created by
// OpenBoltStore is reused, so previously persisted tokens are visible.
func openBoltTokenStoreAt(t *testing.T, dbPath string) *BoltTokenStore {
	t.Helper()
	st, err := OpenBoltStore(dbPath)
	require.NoError(t, err)
	bdb := st.(*bboltStore).DB()
	t.Cleanup(func() { _ = bdb.Close() })
	return NewBoltTokenStore(bdb)
}

// TestBoltTokenStorePersistsAcrossRestart is the regression guard for session
// persistence across restarts: a token saved before the db is closed must still
// be present (with the correct expiry) after the db is re-opened from the same
// file. Before the BoltTokenStore existed, a restart dropped every live session
// and forced re-login.
func TestBoltTokenStorePersistsAcrossRestart(t *testing.T) {
	ts, dbPath, close_ := newBoltTokenStore(t)

	// Validity-only token (TokenStore path): saved, then survives a restart.
	const tok = "session-abc"
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	require.NoError(t, ts.Save(tok, exp))
	got, ok := ts.Lookup(tok)
	require.True(t, ok, "token present before restart")
	assert.True(t, got.Equal(exp), "expiry round-trips before restart: %s != %s", got, exp)

	// A second token must NOT be present (no false positives).
	_, ok = ts.Lookup("never-saved")
	assert.False(t, ok, "unsaved token absent before restart")

	// Simulate a restart: close the db, re-open the same file.
	close_()
	ts2 := openBoltTokenStoreAt(t, dbPath)

	// The persisted token is still there with its original expiry.
	got, ok = ts2.Lookup(tok)
	require.True(t, ok, "token survives restart")
	assert.True(t, got.Equal(exp), "expiry survives restart: %s != %s", got, exp)
	_, ok = ts2.Lookup("never-saved")
	assert.False(t, ok, "unsaved token still absent after restart")
}

// TestBoltTokenStoreSessionPersistsAcrossRestart verifies the SessionStore
// (RBAC) path: a full session (identity + expiry) saved before a restart is
// fully reconstructed after the db is re-opened, so the live token keeps its
// username + role and the user is not silently downgraded to the bootstrap
// admin.
func TestBoltTokenStoreSessionPersistsAcrossRestart(t *testing.T) {
	ts, dbPath, close_ := newBoltTokenStore(t)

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
	ts2 := openBoltTokenStoreAt(t, dbPath)

	got, ok = ts2.LookupSession(tok)
	require.True(t, ok, "session survives restart")
	assert.Equal(t, info.Username, got.Username, "username survives restart")
	assert.Equal(t, info.Role, got.Role, "role survives restart")
	assert.True(t, got.Expiry.Equal(info.Expiry), "expiry survives restart")
}

// TestBoltTokenStoreDeleteAndDeleteAll verifies per-token and bulk deletion
// both clear the bucket, and that the deletions themselves persist across a
// restart (a deleted token does not resurrect).
func TestBoltTokenStoreDeleteAndDeleteAll(t *testing.T) {
	ts, dbPath, close_ := newBoltTokenStore(t)

	exp := time.Now().Add(time.Hour)
	require.NoError(t, ts.Save("keep", exp))
	require.NoError(t, ts.Save("drop", exp))

	// Per-token delete removes only the targeted token.
	require.NoError(t, ts.Delete("drop"))
	_, ok := ts.Lookup("drop")
	assert.False(t, ok, "deleted token absent")
	_, ok = ts.Lookup("keep")
	assert.True(t, ok, "unrelated token still present")

	// Bulk delete clears the rest.
	require.NoError(t, ts.DeleteAll())
	_, ok = ts.Lookup("keep")
	assert.False(t, ok, "DeleteAll cleared the bucket")

	// Re-open: the deletions stick (no resurrection).
	close_()
	ts2 := openBoltTokenStoreAt(t, dbPath)
	_, ok = ts2.Lookup("keep")
	assert.False(t, ok, "deleted token stays gone after restart")
	_, ok = ts2.Lookup("drop")
	assert.False(t, ok, "deleted token stays gone after restart")
}

// TestBoltTokenStoreNilDBGuarded verifies a nil underlying db (misconfiguration
// — e.g. NewBoltTokenStore(nil)) surfaces the documented sentinel error rather
// than panicking, and that Lookups return false rather than crashing.
func TestBoltTokenStoreNilDBGuarded(t *testing.T) {
	ts := NewBoltTokenStore(nil)
	assert.ErrorIs(t, ts.Save("x", time.Now()), ErrTokenStoreUnsupported)
	_, ok := ts.Lookup("x")
	assert.False(t, ok)
	assert.ErrorIs(t, ts.Delete("x"), ErrTokenStoreUnsupported)
	assert.ErrorIs(t, ts.DeleteAll(), ErrTokenStoreUnsupported)
	assert.ErrorIs(t, ts.SaveSession("x", auth.SessionInfo{}), ErrTokenStoreUnsupported)
	_, ok = ts.LookupSession("x")
	assert.False(t, ok)
}
