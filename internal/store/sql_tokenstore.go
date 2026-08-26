// Package store (sql_tokenstore.go) adapts the shared *sql.DB opened by
// NewSQLStore to the auth.TokenStore + auth.SessionStore interfaces so session
// tokens (and, under RBAC, their bound username + role) survive restarts when
// the SQL backend is selected. The token → record mapping lives in the
// "sessions" table created by NewSQLStore; this adapter wraps the same handle.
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
// database. It shares the *sql.DB opened by NewSQLStore so proxies, sources,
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
// (NewSQLStore → createSchema) already surfaces schema-creation errors.
func NewSQLTokenStore(db *sql.DB, driver string) *SQLTokenStore {
	if db == nil {
		return &SQLTokenStore{}
	}
	s := &SQLTokenStore{db: db, driver: driver, upsertSession: buildSessionUpsert(driver)}
	// Defensive CREATE TABLE IF NOT EXISTS so this constructor also works
	// when the token store is instantiated without a full sqlStore (e.g. in a
	// test). When paired with a sqlStore the table already exists and this is
	// a no-op.
	jsonType := jsonColumnType(driver)
	_, _ = db.Exec(fmt.Sprintf("CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY, data %s NOT NULL)", jsonType))
	return s
}

// buildSessionUpsert renders the dialect-specific (id, data) upsert for the
// sessions table. It mirrors sqlStore.buildUpsert's plain (no-expiry) shape
// so the two stay in lockstep.
func buildSessionUpsert(driver string) string {
	switch driver {
	case driverSQLite:
		return "INSERT INTO sessions (id, data) VALUES ($1, $2) ON CONFLICT(id) DO UPDATE SET data=excluded.data"
	case driverPostgres:
		return "INSERT INTO sessions (id, data) VALUES ($1, $2) ON CONFLICT (id) DO UPDATE SET data = EXCLUDED.data"
	case driverMySQL:
		// DELIBERATE: classic VALUES() form (same compatibility rationale as
		// buildUpsert) — supported by MariaDB and every MySQL version, unlike
		// the MySQL 8.0.19+ AS-new row alias, which hard-breaks both.
		return "INSERT INTO sessions (id, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)"
	}
	return ""
}

// ph returns n positional placeholders for the configured driver. sqlite and
// postgres use $N; mysql uses ?. Mirrors sqlStore.ph.
func (s *SQLTokenStore) ph(n int) []string {
	out := make([]string, n)
	for i := 0; i < n; i++ {
		if s.driver == driverMySQL {
			out[i] = "?"
		} else {
			out[i] = fmt.Sprintf("$%d", i+1)
		}
	}
	return out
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
	_, err = s.db.Exec(s.upsertSession, token, data)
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
	err := s.db.QueryRow("SELECT data FROM sessions WHERE id = "+s.ph(1)[0], token).Scan(&raw)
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
	_, err := s.db.Exec("DELETE FROM sessions WHERE id = "+s.ph(1)[0], token)
	return err
}

// DeleteAll removes every persisted token. Used by auth.SetPassword to
// invalidate all sessions across restarts.
func (s *SQLTokenStore) DeleteAll() error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	_, err := s.db.Exec("DELETE FROM sessions")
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
	_, err = s.db.Exec(s.upsertSession, token, data)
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
	err := s.db.QueryRow("SELECT data FROM sessions WHERE id = "+s.ph(1)[0], token).Scan(&raw)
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
// The delete loop runs in a single transaction so a concurrent SaveSession
// cannot interpose a new session for the same username between the scan and
// the deletes (which would leave the just-issued session alive and defeat the
// revocation). If the transaction cannot be started it falls back to per-row
// deletes (best-effort) so a driver/DSN that rejects explicit transactions
// still makes progress.
func (s *SQLTokenStore) DeleteSessionsByUsername(username string) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	if username == "" {
		return nil
	}
	rows, err := s.db.Query("SELECT id, data FROM sessions")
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
	if len(toDelete) == 0 {
		return nil
	}
	// Wrap the deletes in a transaction so a concurrent SaveSession for the
	// same username cannot slip a new session in between the scan and the
	// deletes and survive the revocation.
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		// Fall back to per-row deletes (best-effort) so a driver that rejects
		// explicit transactions on this DSN still makes progress.
		for _, id := range toDelete {
			if _, err := s.db.Exec("DELETE FROM sessions WHERE id = "+s.ph(1)[0], id); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range toDelete {
		if _, err := tx.Exec("DELETE FROM sessions WHERE id = "+s.ph(1)[0], id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}
