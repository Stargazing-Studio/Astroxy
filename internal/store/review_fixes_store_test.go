package store

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.etcd.io/bbolt"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestReviewRestoreRejectsUnrelatedJSON is the archived R15 reproduction: an
// unrelated JSON document must NOT be accepted as a full database snapshot.
// Before the envelope/validation fix, Restore only checked that the body
// deserialized, defaulted the missing maps to empty, and DELETE'd every table —
// so uploading {"description":"not an Astroxy backup"} silently wiped the
// database. Now Restore rejects it before entering the write transaction and
// the existing row survives.
func TestReviewRestoreRejectsUnrelatedJSON(t *testing.T) {
	st, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer st.Close()
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "review-existing-node"}))
	err = st.Restore(context.Background(), strings.NewReader(`{"description":"not an Astroxy backup"}`))
	assert.Error(t, err, "unrelated JSON document accepted as a full database snapshot")
	nodes, err := st.List(context.Background(), Filter{})
	require.NoError(t, err)
	assert.Len(t, nodes, 1, "invalid snapshot deleted existing data")
}

// TestReviewMemStoreRestoreRejectsUnrelatedJSON is the R15 memory-backend half:
// memStore.Restore must apply the same envelope check rather than decoding any
// JSON into its snapshot and swapping the maps.
func TestReviewMemStoreRestoreRejectsUnrelatedJSON(t *testing.T) {
	st := NewMemStore()
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "review-existing-node"}))
	err := st.Restore(context.Background(), strings.NewReader(`{"description":"not an Astroxy backup"}`))
	assert.Error(t, err, "memory backend accepted an unrelated JSON document")
	nodes, err := st.List(context.Background(), Filter{})
	require.NoError(t, err)
	assert.Len(t, nodes, 1, "memory backend wiped existing data on an invalid snapshot")
}

// TestReviewBoltStoreRestoreRejectsForeignBboltFile is the R15 bbolt half: a
// syntactically valid bbolt file that is not an Astroxy backup (here, it has a
// bucket set that is not the four managed buckets) must be rejected, not
// treated as an empty snapshot that clears the live store.
func TestReviewBoltStoreRestoreRejectsForeignBboltFile(t *testing.T) {
	foreignPath := filepath.Join(t.TempDir(), "foreign.db")
	foreign, err := bbolt.Open(foreignPath, 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, foreign.Update(func(tx *bbolt.Tx) error {
		_, e := tx.CreateBucketIfNotExists([]byte("something-else"))
		return e
	}))
	require.NoError(t, foreign.Close())
	raw, err := os.ReadFile(foreignPath)
	require.NoError(t, err)

	st, err := OpenBoltStore(filepath.Join(t.TempDir(), "live.db"))
	require.NoError(t, err)
	defer st.Close()
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "review-existing-node"}))

	err = st.Restore(context.Background(), bytes.NewReader(raw))
	assert.Error(t, err, "a valid-but-foreign bbolt file was accepted as an Astroxy backup")
	nodes, err := st.List(context.Background(), Filter{})
	require.NoError(t, err)
	assert.Len(t, nodes, 1, "foreign bbolt restore cleared the live store")
}

// TestReviewRestoreRejectsKeyRecordMismatch verifies the key/record consistency
// check: a snapshot whose map key does not match the record's own ID is
// rejected rather than silently re-keying the record.
func TestReviewRestoreRejectsKeyRecordMismatch(t *testing.T) {
	st, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer st.Close()
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "review-existing-node"}))

	body := `{"format":"astroxy","version":1,"proxies":{"wrong-key":{"id":"other"}},"sources":{},"users":{}}`
	err = st.Restore(context.Background(), strings.NewReader(body))
	assert.Error(t, err, "key/record mismatch must be rejected")

	nodes, err := st.List(context.Background(), Filter{})
	require.NoError(t, err)
	assert.Len(t, nodes, 1, "rejected snapshot must not clear existing data")
}

// TestReviewRestoreRejectsMissingRequiredCollections verifies the required
// collection check: an envelope that carries the format marker but omits
// proxies/sources/users is rejected (a genuine Backup always emits them).
func TestReviewRestoreRejectsMissingRequiredCollections(t *testing.T) {
	st, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer st.Close()
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "review-existing-node"}))

	for _, body := range []string{
		`{"format":"astroxy","version":1}`,
		`{"format":"astroxy","version":1,"proxies":null,"sources":{},"users":{}}`,
		`{"format":"wrong","version":1,"proxies":{},"sources":{},"users":{}}`,
		`{"format":"astroxy","version":999,"proxies":{},"sources":{},"users":{}}`,
	} {
		err := st.Restore(context.Background(), strings.NewReader(body))
		assert.Error(t, err, "body must be rejected: %s", body)
	}

	nodes, err := st.List(context.Background(), Filter{})
	require.NoError(t, err)
	assert.Len(t, nodes, 1, "rejected snapshots must not clear existing data")
}

// TestReviewBackupCarriesEnvelope verifies that both JSON backends emit the
// format marker + version that Restore requires, i.e. Restore accepts exactly
// what Backup writes.
func TestReviewBackupCarriesEnvelope(t *testing.T) {
	ctx := context.Background()

	sqlSt, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer sqlSt.Close()
	require.NoError(t, sqlSt.Save(ctx, model.Proxy{ID: "n1"}))

	for name, st := range map[string]Store{
		"sqlite": sqlSt,
		"mem":    NewMemStore(),
	} {
		var buf bytes.Buffer
		require.NoError(t, st.Backup(ctx, &buf), name)

		var env map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(buf.Bytes(), &env), name)
		assert.JSONEq(t, `"astroxy"`, string(env["format"]), "%s backup format marker", name)
		assert.JSONEq(t, `1`, string(env["version"]), "%s backup version", name)
		for _, key := range []string{"proxies", "sources", "users"} {
			assert.Contains(t, env, key, "%s backup must carry %q", name, key)
		}
	}
}

// TestReviewBoltStoreEmptyBackupRestores guards the bbolt bucket-structure
// check against a false rejection: a backup taken from an EMPTY store must
// still round-trip, which holds only if bbolt persists the (empty) buckets
// created by OpenBoltStore. If it did not, a legitimate empty backup would be
// rejected as foreign.
func TestReviewBoltStoreEmptyBackupRestores(t *testing.T) {
	ctx := context.Background()
	src, err := OpenBoltStore(filepath.Join(t.TempDir(), "src.db"))
	require.NoError(t, err)
	defer src.Close()

	var buf bytes.Buffer
	require.NoError(t, src.Backup(ctx, &buf))

	dst, err := OpenBoltStore(filepath.Join(t.TempDir(), "dst.db"))
	require.NoError(t, err)
	defer dst.Close()
	require.NoError(t, dst.Restore(ctx, bytes.NewReader(buf.Bytes())), "an empty store's own backup must be accepted")

	nodes, err := dst.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Empty(t, nodes)
}

// TestReviewSQLCreateTableStatementsPerDriver is the R16 DDL guard. MySQL
// cannot be run here, so the generated DDL is asserted directly: MySQL must use
// a bounded VARCHAR primary key (InnoDB rejects an unbounded TEXT key with
// error 1170), while sqlite/postgres keep TEXT PRIMARY KEY.
func TestReviewSQLCreateTableStatementsPerDriver(t *testing.T) {
	mysql := strings.Join(sqlCreateTableStatements(driverMySQL), "\n")
	assert.Contains(t, mysql, "id VARCHAR(255) NOT NULL PRIMARY KEY",
		"mysql must use a bounded VARCHAR primary key")
	assert.NotContains(t, mysql, "id TEXT PRIMARY KEY", "mysql must not declare a TEXT primary key")
	assert.Contains(t, mysql, "data JSON NOT NULL")
	assert.Contains(t, mysql, "expires_at DATETIME NULL")

	for _, driver := range []string{driverSQLite, driverPostgres} {
		stmts := strings.Join(sqlCreateTableStatements(driver), "\n")
		assert.Contains(t, stmts, "id TEXT PRIMARY KEY", "%s keeps TEXT primary key", driver)
		assert.NotContains(t, stmts, "VARCHAR(255)", "%s must not use a mysql-shaped key", driver)
	}

	assert.Contains(t, strings.Join(sqlCreateTableStatements(driverPostgres), "\n"), "data JSONB NOT NULL")
	assert.Contains(t, strings.Join(sqlCreateTableStatements(driverSQLite), "\n"), "data JSON NOT NULL")

	// The metadata table keeps source initialization separate from source records.
	for _, driver := range []string{driverSQLite, driverMySQL, driverPostgres} {
		assert.Len(t, sqlCreateTableStatements(driver), 5, "%s table count", driver)
	}
}

// TestReviewSQLTokenStoreDDLPerDriver guards the standalone SQLTokenStore's own
// sessions DDL (NewSQLTokenStore without a paired sqlStore): it must reuse the
// same per-driver primary-key handling, otherwise a MySQL token store still
// fails to initialize with error 1170.
func TestReviewSQLTokenStoreDDLPerDriver(t *testing.T) {
	mysql := sqlCreateTable(driverMySQL, "sessions", false)
	assert.Contains(t, mysql, "sessions (id VARCHAR(255) NOT NULL PRIMARY KEY",
		"mysql token store must use a bounded VARCHAR primary key")
	assert.NotContains(t, mysql, "TEXT PRIMARY KEY")

	for _, driver := range []string{driverSQLite, driverPostgres} {
		stmt := sqlCreateTable(driver, "sessions", false)
		assert.Contains(t, stmt, "sessions (id TEXT PRIMARY KEY", "%s keeps TEXT primary key", driver)
		assert.NotContains(t, stmt, "VARCHAR(255)", "%s must not use a mysql-shaped key", driver)
	}

	// The token store's DDL must be byte-identical to the one createSchema uses
	// for the same table, so the two construction paths never diverge.
	for _, driver := range []string{driverSQLite, driverMySQL, driverPostgres} {
		all := sqlCreateTableStatements(driver)
		assert.Contains(t, all, sqlCreateTable(driver, "sessions", false),
			"%s: token-store sessions DDL must match createSchema's", driver)
	}
}
