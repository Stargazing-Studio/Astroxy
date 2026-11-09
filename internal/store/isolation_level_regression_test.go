package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// This file pins the SERIALIZABLE isolation level SaveUser opens its
// uniqueness-scan-then-upsert transaction with. The level is passed through
// database/sql as sql.TxOptions.Isolation to the driver's ConnBeginTx, so the
// only place it is observable is the driver itself. A stub driver registered
// under a private name records the options it is handed; the real sqlite driver
// deliberately ignores the hint, so a behavior-only test against sqlite cannot
// see it at all.

// recordingDriver is a minimal database/sql driver that records every
// BeginTx option set it is handed. The only statement it needs to serve is the
// schema creation DDL (which it completes as a no-op) plus a users scan
// returning zero rows.
type recordingDriver struct {
	mu       sync.Mutex
	beginCtx []driver.TxOptions
	// userRows, when non-nil, is what a "SELECT id, data FROM users" returns.
	// Tests set it before calling SaveUser to exercise the uniqueness scan.
	userRows   [][2]driver.Value
	beginError error
}

var testDriverRegistry sync.Map // driverName -> *recordingDriver

func (d *recordingDriver) record(opts driver.TxOptions) {
	d.mu.Lock()
	d.beginCtx = append(d.beginCtx, opts)
	d.mu.Unlock()
}

// setUserRows installs the rows the next users scan will see.
func (d *recordingDriver) setUserRows(rows [][2]driver.Value) {
	d.mu.Lock()
	d.userRows = rows
	d.mu.Unlock()
}

func (d *recordingDriver) rows() [][2]driver.Value {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([][2]driver.Value(nil), d.userRows...)
}

// recordedBeginTx returns a copy of the recorded option sets.
func (d *recordingDriver) recordedBeginTx() []driver.TxOptions {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]driver.TxOptions(nil), d.beginCtx...)
}

func (d *recordingDriver) Open(name string) (driver.Conn, error) { return &recordingConn{d: d}, nil }

type recordingConn struct{ d *recordingDriver }

func (c *recordingConn) Prepare(query string) (driver.Stmt, error) {
	return &recordingStmt{c: c, query: query}, nil
}
func (c *recordingConn) Close() error              { return nil }
func (c *recordingConn) Begin() (driver.Tx, error) { return &recordingTx{}, nil }

// BeginTx is the seam under test: database/sql calls it with the TxOptions the
// store passed to (*sql.DB).BeginTx, which is the only point at which the
// requested isolation level is observable — the sqlite driver ignores the hint.
// It records the options and returns a real transaction so SaveUser proceeds
// past BeginTx. (Returning driver.ErrSkip here would make database/sql surface
// the sentinel as an error to the caller rather than falling back to Begin.)
func (c *recordingConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.d.record(opts)
	if c.d.beginError != nil {
		return nil, c.d.beginError
	}
	return recordingTx{}, nil
}

func TestSessionRevocationReportsTransactionStartFailure(t *testing.T) {
	s, d := newRecordingStore(t, "astroxy_session_begin_failure")
	d.beginError = errors.New("transaction unavailable")
	tokens := NewSQLTokenStore(s.db, driverSQLite)
	require.ErrorIs(t, tokens.DeleteSessionsByUsername("alice"), d.beginError)
}

func TestUserChangeChecksAndWriteShareSerializableTransaction(t *testing.T) {
	s, d := newRecordingStore(t, "astroxy_change_user_serializable")
	_, err := s.ChangeUser(context.Background(), "alice", func(*User) (*User, error) { return &User{ID: "alice", Username: "alice", Role: RoleAdmin}, nil })
	require.NoError(t, err)
	opts := d.recordedBeginTx()
	require.Len(t, opts, 1)
	require.Equal(t, driver.IsolationLevel(sql.LevelSerializable), opts[0].Isolation)
}

type recordingTx struct{}

func (recordingTx) Commit() error   { return nil }
func (recordingTx) Rollback() error { return nil }

type recordingStmt struct {
	c     *recordingConn
	query string
}

func (s *recordingStmt) Close() error  { return nil }
func (s *recordingStmt) NumInput() int { return -1 }

// ExecContext answers schema DDL and any other statement with an empty result.
func (s *recordingStmt) ExecContext(_ context.Context, _ []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}

// QueryContext serves the "SELECT id, data FROM users" scan with the driver's
// configured rows (none by default), so SaveUser proceeds past the uniqueness
// scan to the write. Schema DDL goes through Exec, not Query, so it is not
// affected.
func (s *recordingStmt) QueryContext(_ context.Context, _ []driver.NamedValue) (driver.Rows, error) {
	rows := s.c.d.rows()
	if len(rows) == 0 {
		return &emptyRows{}, nil
	}
	return &sliceRows{rows: rows}, nil
}

func (s *recordingStmt) Exec(_ []driver.Value) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}
func (s *recordingStmt) Query(_ []driver.Value) (driver.Rows, error) { return &emptyRows{}, nil }

// emptyRows is a driver.Rows with the users columns and no rows.
type emptyRows struct{}

func (emptyRows) Columns() []string { return []string{"id", "data"} }
func (emptyRows) Close() error      { return nil }
func (emptyRows) Next([]driver.Value) error {
	return io.EOF
}

// sliceRows serves a fixed set of [id, data] rows.
type sliceRows struct {
	rows [][2]driver.Value
	i    int
}

func (r *sliceRows) Columns() []string { return []string{"id", "data"} }
func (r *sliceRows) Close() error      { return nil }
func (r *sliceRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	dest[0], dest[1] = r.rows[r.i][0], r.rows[r.i][1]
	r.i++
	return nil
}

// newRecordingStore opens a bare sqlStore over the recording driver, bypassing
// OpenSQLStore (which would reject the driver name and would run sqlite-only
// DSN normalisation). The struct literal mirrors OpenSQLStore's construction:
// precomputed upsert statements plus the driver label used for dialect picks.
func newRecordingStore(t *testing.T, driverName string) (*sqlStore, *recordingDriver) {
	t.Helper()
	d := &recordingDriver{}
	testDriverRegistry.Store(driverName, d)
	sql.Register(driverName, d)
	db, err := sql.Open(driverName, "stub")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	s := &sqlStore{db: db, driver: driverSQLite}
	s.upsertProxy = sqlUpsert(driverSQLite, "proxies", true)
	s.upsertSource = sqlUpsert(driverSQLite, "sources", false)
	s.upsertUser = sqlUpsert(driverSQLite, "users", false)
	s.upsertSession = sqlUpsert(driverSQLite, "sessions", false)
	return s, d
}

// TestSaveUserBeginsTxAtSerializableIsolation asserts the option database/sql
// forwards to the driver is actually sql.LevelSerializable — the level the
// scan-then-upsert uniqueness check depends on to close the cross-process
// duplicate-username race. Without the assertion, a silent drop of the option
// would leave the race open with every other test still green.
func TestSaveUserBeginsTxAtSerializableIsolation(t *testing.T) {
	s, d := newRecordingStore(t, "astroxy_recording_serializable_test")

	err := s.SaveUser(context.Background(), User{ID: "u1", Username: "alice"})
	require.NoError(t, err)

	opts := d.recordedBeginTx()
	require.NotEmpty(t, opts, "SaveUser must open a transaction (BeginTx was never called)")
	txOpts := opts[len(opts)-1]
	assert.Equal(t, driver.IsolationLevel(sql.LevelSerializable), txOpts.Isolation,
		"SaveUser must begin its scan-then-upsert transaction at SERIALIZABLE")

	// LevelSerializable's numeric value is the portable, driver-independent
	// assertion (default=0, read-uncommitted=1, read-committed=2, write-committed=3,
	// repeatable-read=4, snapshot=5, serializable=6). Asserting it explicitly
	// catches a constant swap that the symbolic comparison above would miss only
	// if both sides were changed together.
	assert.Equal(t, 6, int(txOpts.Isolation), "SQL isolation 6 is SERIALIZABLE")
}

// TestSaveUserIsolationIsNotReadCommitted is the negative control: the test
// above would also pass if every transaction were opened at SERIALIZABLE by
// accident, so assert the recorded level is NOT a weaker one that would leave
// the scan-then-upsert race open.
func TestSaveUserIsolationIsNotWeakerThanSerializable(t *testing.T) {
	s, d := newRecordingStore(t, "astroxy_recording_weaker_test")

	require.NoError(t, s.SaveUser(context.Background(), User{ID: "u1", Username: "bob"}))

	opts := d.recordedBeginTx()
	require.NotEmpty(t, opts)
	level := opts[len(opts)-1].Isolation
	assert.NotEqual(t, driver.IsolationLevel(sql.LevelReadCommitted), level)
	assert.NotEqual(t, driver.IsolationLevel(sql.LevelReadUncommitted), level)
	assert.NotEqual(t, driver.IsolationLevel(sql.LevelRepeatableRead), level)
	assert.NotEqual(t, driver.IsolationLevel(sql.LevelDefault), level)
}

// TestSaveUserRejectsDuplicateUsernameUnderStubDriver proves the stub really
// drives SaveUser's uniqueness scan (rather than short-circuiting somewhere
// unexpected): a username already held by another ID must be rejected with
// ErrUsernameTaken, and the transaction must still have been opened at
// SERIALIZABLE — the level that makes the scan-then-upsert atomic.
func TestSaveUserRejectsDuplicateUsernameUnderStubDriver(t *testing.T) {
	const driverName = "astroxy_recording_dup_test"
	s, d := newRecordingStore(t, driverName)

	stub, ok := testDriverRegistry.Load(driverName)
	require.True(t, ok)
	stub.(*recordingDriver).setUserRows([][2]driver.Value{
		{"other-id", []byte(`{"id":"other-id","username":"carol"}`)},
	})

	err := s.SaveUser(context.Background(), User{ID: "new-id", Username: "carol"})
	require.Error(t, err, "a username already taken by another ID must be rejected")
	assert.ErrorIs(t, err, ErrUsernameTaken)

	opts := d.recordedBeginTx()
	require.NotEmpty(t, opts)
	assert.Equal(t, driver.IsolationLevel(sql.LevelSerializable), opts[len(opts)-1].Isolation)
}
