// Package store (sql_tokenstore.go) adapts the shared *sql.DB opened by
// OpenSQLStore to the auth.TokenStore + auth.SessionStore interfaces so session
// tokens (and, under RBAC, their bound username + role) survive restarts when
// the SQL backend is selected. The token → record mapping lives in the
// "sessions" table created by OpenSQLStore; this adapter wraps the same handle.
//
// It mirrors BoltTokenStore (bolt_tokenstore.go) method-for-method and reuses
// the package-scope sessionRecord struct so records written by either the
// validity-only TokenStore path or the full-identity SessionStore path
// deserialize cleanly for the other.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
)

// SQLTokenStore persists auth session tokens in the "sessions" table of a SQL
// database. It shares the *sql.DB opened by OpenSQLStore so proxies, sources,
// users, and sessions live in one database. It is safe for concurrent use
// (database/sql serializes access to the pool).
//
// SQLTokenStore implements both auth.TokenStore (validity-only, for the legacy
// password-only path and the in-memory test helper) and auth.SessionStore
// (full identity, for RBAC). auth.New upgrades to SessionStore via a type
// assertion when it is available, so a restart re-establishes the username +
// role on the live token without forcing a re-login.
type SQLTokenStore struct {
	db            *sql.DB
	driver        string
	upsertSession string // dialect-specific upsert for (id, data)
}

// Compile-time checks: SQLTokenStore implements both auth.TokenStore and
// auth.SessionStore, matching BoltTokenStore so auth.New's type assertion
// works against either backend.
var (
	_ auth.TokenStore   = (*SQLTokenStore)(nil)
	_ auth.SessionStore = (*SQLTokenStore)(nil)
)

// NewSQLTokenStore wraps db as a TokenStore/SessionStore. driver is the
// public driver name ("sqlite"/"mysql"/"postgres") used to render the
// dialect-specific upsert; it must match the driver db was opened with.
// The "sessions" table is created idempotently so a standalone token store
// (not paired with a full sqlStore) also works. A CREATE TABLE failure is
// not surfaced here (the Store.TokenStore accessor this is called from
// cannot return an error), but it is observable: a genuinely broken handle
// will fail again on the next Save/Lookup, and the paired-sqlStore path
// (OpenSQLStore → createSchema) already surfaces schema-creation errors.
func NewSQLTokenStore(db *sql.DB, driver string) *SQLTokenStore {
	if db == nil {
		return &SQLTokenStore{}
	}
	s := &SQLTokenStore{db: db, driver: driver, upsertSession: sqlUpsert(driver, "sessions", false)}
	// Defensive CREATE TABLE IF NOT EXISTS so this constructor also works
	// when the token store is instantiated without a full sqlStore (e.g. in a
	// test). When paired with a sqlStore the table already exists and this is
	// a no-op.
	jsonType := jsonColumnType(driver)
	_, _ = db.ExecContext(context.Background(), fmt.Sprintf("CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY, data %s NOT NULL)", jsonType))
	return s
}

// Save persists token → expiry (validity-only), overwriting any prior value.
// Under RBAC the SessionStore path (SaveSession) is preferred because it also
// carries the identity; both write the same table+key, so the richer record
// wins when both are issued for the same token.
func (s *SQLTokenStore) Save(token string, expiry time.Time) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	data, err := json.Marshal(sessionRecord{Expiry: expiry})
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(context.Background(), s.upsertSession, token, data)
	return err
}

// Lookup returns the expiry recorded for token and whether it exists. It
// reads only the Expiry field, so it works for records written by either Save
// or SaveSession.
func (s *SQLTokenStore) Lookup(token string) (time.Time, bool) {
	if s.db == nil {
		return time.Time{}, false
	}
	var raw []byte
	err := s.db.QueryRowContext(context.Background(), "SELECT data FROM sessions WHERE id = "+sqlPlaceholder(s.driver, 1), token).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false
	}
	if err != nil {
		return time.Time{}, false
	}
	var rec sessionRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return time.Time{}, false
	}
	return rec.Expiry, true
}

// Delete removes a single token. Safe to call with an unknown token (DELETE on
// a missing row returns success).
func (s *SQLTokenStore) Delete(token string) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	_, err := s.db.ExecContext(context.Background(), "DELETE FROM sessions WHERE id = "+sqlPlaceholder(s.driver, 1), token)
	return err
}

// DeleteAll removes every persisted token. Used by auth.SetPassword to
// invalidate all sessions across restarts.
func (s *SQLTokenStore) DeleteAll() error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	_, err := s.db.ExecContext(context.Background(), "DELETE FROM sessions")
	return err
}

// --- SessionStore (RBAC full-identity persistence) -------------------------

// SaveSession persists the full session (token → identity + expiry). It
// overwrites any validity-only record written by Save, so the richer record
// (carrying username + role) is the one that survives.
func (s *SQLTokenStore) SaveSession(token string, info auth.SessionInfo) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	data, err := json.Marshal(sessionRecord{
		Expiry:   info.Expiry,
		Username: info.Username,
		Role:     info.Role,
	})
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(context.Background(), s.upsertSession, token, data)
	return err
}

// LookupSession returns the full session info for token. Records written by
// the validity-only Save path have empty Username/Role; such a token still
// validates (its Expiry is intact) but carries no identity, so the RBAC
// middleware treats it as the bootstrap admin — matching the legacy behavior
// where a password-only session is the admin.
func (s *SQLTokenStore) LookupSession(token string) (auth.SessionInfo, bool) {
	if s.db == nil {
		return auth.SessionInfo{}, false
	}
	var raw []byte
	err := s.db.QueryRowContext(context.Background(), "SELECT data FROM sessions WHERE id = "+sqlPlaceholder(s.driver, 1), token).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.SessionInfo{}, false
	}
	if err != nil {
		return auth.SessionInfo{}, false
	}
	var rec sessionRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return auth.SessionInfo{}, false
	}
	return auth.SessionInfo{Expiry: rec.Expiry, Username: rec.Username, Role: rec.Role}, true
}

// DeleteSession removes a single session. Safe to call with an unknown token.
func (s *SQLTokenStore) DeleteSession(token string) error {
	return s.Delete(token) // same table + key
}

// DeleteAllSessions removes every persisted session. Used by auth.SetPassword
// to invalidate all RBAC sessions across restarts.
func (s *SQLTokenStore) DeleteAllSessions() error {
	return s.DeleteAll() // same table
}

// DeleteSessionsByUsername removes every persisted session whose bound username
// matches. It iterates the sessions table, unmarshals each record, and deletes
// the ones whose Username equals the given value. Used by
// auth.InvalidateUserSessions to revoke a single user's persisted sessions
// (e.g. after a password change) without affecting other users. Safe to call
// with an unknown username (a no-op). A nil db yields ErrTokenStoreUnsupported,
// matching the other methods.
//
// The scan AND the deletes run inside ONE transaction — mirroring
// BoltTokenStore's single-Update shape — so a concurrent SaveSession for the
// same username cannot slip a new session in between the scan and the deletes
// and survive the revocation. If the transaction cannot even be started the
// method degrades to a non-atomic best-effort sweep on the raw pool: in that
// mode there is no atomicity guarantee at all (a racing SaveSession may escape
// revocation, matching the pre-transaction behavior of this method), but
// per-row deletes still make progress on a driver/DSN that rejects explicit
// transactions.
func (s *SQLTokenStore) DeleteSessionsByUsername(username string) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	if username == "" {
		return nil
	}
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		// Degraded best-effort path (no atomicity); see doc comment above.
		return s.deleteSessionsByUsername(context.Background(), s.db, username)
	}
	if err := s.deleteSessionsByUsername(context.Background(), tx, username); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// sqlQuerier is satisfied by both *sql.DB and *sql.Tx, letting the sweep body
// below run on either handle: inside a transaction for atomicity, or directly
// on the pool only as the degraded fallback when BeginTx itself fails.
type sqlQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// deleteSessionsByUsername scans the sessions table via q and deletes every
// row bound to username, all on that single handle. Matching IDs are fully
// collected and the rows closed before any delete runs — required on a
// *sql.Tx, which multiplexes a single connection.
func (s *SQLTokenStore) deleteSessionsByUsername(ctx context.Context, q sqlQuerier, username string) error {
	rows, err := q.QueryContext(ctx, "SELECT id, data FROM sessions")
	if err != nil {
		return err
	}
	var toDelete []string
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		var rec sessionRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			// Skip malformed records rather than failing the whole sweep; a
			// corrupt record is already unreadable and will be ignored by
			// LookupSession, so leaving it in place is safe.
			continue
		}
		if rec.Username == username {
			toDelete = append(toDelete, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range toDelete {
		if _, err := q.ExecContext(ctx, "DELETE FROM sessions WHERE id = "+sqlPlaceholder(s.driver, 1), id); err != nil {
			return err
		}
	}
	return nil
}
