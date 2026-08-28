// Package store (sqlstore.go) implements the Store interface over a SQL
// database (sqlite/mysql/postgres) using a JSON-document-column schema: each
// table is (id TEXT PK, data JSON/JSONB) with the proxies table additionally
// carrying an expires_at column so DeleteStale can push the expiry filter
// into the database. The whole model.Proxy (including Transport) is
// marshaled into the data column; List reads all rows, unmarshals, and
// reuses the Go-side matches() filter from store.go so filter semantics are
// byte-identical to bbolt/mem. BulkSave is a dialect-specific upsert wrapped
// in a transaction. Backup/Restore use a JSON snapshot isomorphic to
// memStore's memSnapshot (plus a sessions field), so snapshots are portable
// across the mem and SQL backends.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"

	_ "github.com/go-sql-driver/mysql" // registers driver "mysql"
	_ "github.com/jackc/pgx/v5/stdlib" // registers driver "pgx"
	_ "modernc.org/sqlite"             // registers driver "sqlite" (pure Go, no CGO)
)

// sqlSupportedDrivers is the set of public, config-facing SQL driver names
// this package understands. They are NOT necessarily the database/sql
// registration names: driverNameFor maps them at open time ("postgres" →
// "pgx", since pgx/v5's stdlib subpackage registers under that name), while
// sqlite and mysql register under their own names.
const (
	driverSQLite   = "sqlite"
	driverMySQL    = "mysql"
	driverPostgres = "postgres"
)

// sqlStore implements Store over a SQL database.
type sqlStore struct {
	db     *sql.DB
	driver string
	// Dialect-specific upsert statements, precomputed at construction.
	upsertProxy   string
	upsertSource  string
	upsertUser    string
	upsertSession string
	// JSON column type name used in DDL: "JSON" (sqlite/mysql) or "JSONB"
	// (postgres).
	jsonType string
	// expiresAtType is the DDL type for the proxies.expires_at column:
	// "TIMESTAMPTZ" for sqlite/postgres, "DATETIME NULL" for mysql (mysql has no
	// TIMESTAMPTZ; DATETIME avoids TIMESTAMP's Y2038 saturation).
	expiresAtType string
}

// Compile-time interface check.
var _ Store = (*sqlStore)(nil)

// Open selects and opens the storage backend described by sc. An empty or
// "bbolt" Driver opens bbolt at sc.Path; "sqlite"/"mysql"/"postgres" open the
// SQL backend at sc.DSN. Any other Driver value is an error. It is the
// factory used by main.go so the process picks the backend from a single
// config field without importing each constructor.
func Open(sc config.StoreConfig) (Store, error) {
	switch sc.Driver {
	case "", "bbolt":
		return OpenBoltStore(sc.Path)
	case driverSQLite, driverMySQL, driverPostgres:
		return OpenSQLStore(sc.Driver, sc.DSN)
	default:
		return nil, fmt.Errorf("store.driver %q is not supported", sc.Driver)
	}
}

// OpenSQLStore opens (or creates) a SQL database for driver named by driver at
// the connection string dsn, ensures the four tables (proxies/sources/users/
// sessions) exist, and returns a Store. driver must be one of sqlite, mysql,
// postgres; dsn is passed verbatim to database/sql except that mysql DSNs are
// normalized to carry parseTime=true (see ensureMySQLParseTime) and sqlite
// DSNs get the WAL + busy_timeout PRAGMAs injected in modernc's _pragma= DSN
// form so they apply to every pooled connection (see ensureSQLitePragmas).
// For sqlite a bare file path or "file:" URI is accepted (the parent directory
// is created, mirroring OpenBoltStore).
func OpenSQLStore(driver, dsn string) (Store, error) {
	switch driver {
	case driverSQLite, driverMySQL, driverPostgres:
	default:
		return nil, fmt.Errorf("store: unsupported sql driver %q", driver)
	}

	// Normalize the DSN before opening: sqlite gets parent-dir creation (see
	// ensureSQLiteParentDir) and per-connection PRAGMAs (see
	// ensureSQLitePragmas), mysql gets a guaranteed parseTime=true (see
	// ensureMySQLParseTime). All run here — at the store layer — so every
	// caller gets them, including ones that bypass config.
	if driver == driverSQLite {
		if err := ensureSQLiteParentDir(dsn); err != nil {
			return nil, fmt.Errorf("prepare sqlite path: %w", err)
		}
		dsn = ensureSQLitePragmas(dsn)
	}
	dsn = ensureMySQLParseTime(driver, dsn)

	db, err := sql.Open(driverNameFor(driver), dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", driver, err)
	}
	// Verify connectivity before we proceed — sql.Open is lazy and a bad DSN
	// otherwise surfaces only on the first query.
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping %s: %w", driver, err)
	}

	// Pool sizing. modernc/sqlite with WAL supports multiple readers + one
	// writer, but a small cap keeps lock contention low; mysql/postgres can
	// comfortably handle a larger pool. Leave the rest of the pool knobs at
	// the database/sql defaults.
	switch driver {
	case driverSQLite:
		// Cap at 4 to avoid "database is locked" under concurrent writes; WAL
		// lets readers proceed alongside the single writer, modernc
		// serializes internally, and every connection carries the DSN-level
		// busy_timeout (see ensureSQLitePragmas), so a small pool is plenty.
		db.SetMaxOpenConns(4)
	case driverMySQL, driverPostgres:
		db.SetMaxOpenConns(16)
	}

	s := &sqlStore{
		db:            db,
		driver:        driver,
		jsonType:      jsonColumnType(driver),
		expiresAtType: expiresAtColumnType(driver),
	}
	s.upsertProxy = sqlUpsert(driver, "proxies", true)
	s.upsertSource = sqlUpsert(driver, "sources", false)
	s.upsertUser = sqlUpsert(driver, "users", false)
	s.upsertSession = sqlUpsert(driver, "sessions", false)

	if err := s.createSchema(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	return s, nil
}

// driverNameFor maps the public driver name to the database/sql registration
// name. "postgres" maps to "pgx" (the stdlib subpackage of pgx/v5 registers
// under that name); sqlite and mysql register under their own names.
func driverNameFor(driver string) string {
	switch driver {
	case driverPostgres:
		return "pgx"
	default:
		return driver
	}
}

// jsonColumnType returns the DDL type for a JSON column: "JSONB" for postgres
// (cheaper storage + indexing), "JSON" for sqlite and mysql.
func jsonColumnType(driver string) string {
	if driver == driverPostgres {
		return "JSONB"
	}
	return "JSON"
}

// expiresAtColumnType returns the DDL type for the proxies.expires_at column:
// "TIMESTAMPTZ" for sqlite and postgres, "DATETIME NULL" for mysql. mysql's
// native TIMESTAMP is a 32-bit signed seconds-since-epoch and saturates at
// 2038-01-19 03:14:07 UTC, which would silently corrupt post-Y2038 expiry
// values (and the codebase already writes times well beyond that in tests);
// DATETIME is a 64-bit year 1..10000 field with the same nullable semantics, so
// it is the correct column type for an unbounded expiry timestamp. mysql has no
// TIMESTAMPTZ type.
func expiresAtColumnType(driver string) string {
	if driver == driverMySQL {
		return "DATETIME NULL"
	}
	return "TIMESTAMPTZ"
}

// ensureSQLiteParentDir creates the parent directory of the sqlite file so a
// fresh deployment does not die on the driver's opaque "unable to open
// database file" Ping error. Both accepted DSN shapes are handled: bare file
// paths (data/astroxy.db) and file:-style URIs (file:data/x.db?_pragma=...) —
// the URI shape is the one the README recommends, and modernc.org/sqlite does
// NOT create missing parent directories for it either. Memory DSNs have no
// backing path and are skipped (":memory:", "file::memory:", with or without a
// query such as ?cache=shared). A mkdir failure is returned so a misconfigured
// read-only parent surfaces here with a clear message rather than as an opaque
// Ping error.
func ensureSQLiteParentDir(dsn string) error {
	if dsn == "" || dsn == ":memory:" {
		return nil
	}
	path := dsn
	if strings.HasPrefix(path, "file:") {
		// Strip the scheme and drop any query/options after "?", then treat the
		// remainder like a plain path. An empty remainder or ":memory:" is an
		// in-memory database with nothing to create.
		path = strings.TrimPrefix(path, "file:")
		if q := strings.IndexByte(path, '?'); q >= 0 {
			path = path[:q]
		}
		if path == "" || path == ":memory:" {
			return nil
		}
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create sqlite parent dir %q: %w", dir, err)
		}
	}
	return nil
}

// ensureMySQLParseTime returns dsn guaranteed to carry a parseTime query
// parameter for mysql connections; non-mysql drivers are returned untouched,
// as is an empty mysql DSN (Validate rejects that upstream).
//
// WHY parseTime matters: without it the go-sql-driver scans DATETIME/TIMESTAMP
// columns as []byte instead of time.Time, which silently breaks the
// proxies.expires_at round-trip — Save writes a time.Time, DeleteStale's range
// compare never matches the stored text, and Backup's typed decode fails.
//
// WHY this lives at the store layer rather than config.ApplyDefaults: opening
// through OpenSQLStore guarantees every caller gets the flag, including ones
// that bypass config (tests, embedders), while the operator's configured DSN
// stays byte-literal — the API export/import placeholder guard compares the
// raw value, and a config-layer rewrite used to turn "<redacted>" into
// "<redacted>?parseTime=true" and slip past the import rejection.
func ensureMySQLParseTime(driver, dsn string) string {
	if driver != driverMySQL || dsn == "" || dsnHasParseTime(dsn) {
		return dsn
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "parseTime=true"
}

// dsnHasParseTime reports whether the mysql DSN's query string already carries
// a parseTime parameter (any value), so ensureMySQLParseTime does not append a
// duplicate.
func dsnHasParseTime(dsn string) bool {
	q := strings.IndexByte(dsn, '?')
	if q < 0 {
		return false
	}
	for _, kv := range strings.Split(dsn[q+1:], "&") {
		k, _, _ := strings.Cut(kv, "=")
		if k == "parseTime" {
			return true
		}
	}
	return false
}

// sqliteDSNPragmas are the connection PRAGMAs every sqlite connection in the
// pool needs, expressed in modernc.org/sqlite DSN form (_pragma=name(value)):
// WAL journalling and a 5-second busy timeout. busy_timeout is strictly
// per-connection state, so it must ride the DSN — a db.Exec("PRAGMA ...")
// lands on one pooled connection only and leaves the rest of the pool at
// timeout 0 ("database is locked" under concurrent writes). WAL is
// database-persistent but harmless (a no-op) to re-apply per connection.
var sqliteDSNPragmas = []string{"journal_mode(WAL)", "busy_timeout(5000)"}

// ensureSQLitePragmas returns dsn with every missing entry of sqliteDSNPragmas
// appended as a _pragma query parameter. An empty DSN is returned untouched.
// Both accepted DSN shapes get the parameters: bare paths (modernc accepts
// query parameters after "?" on a bare path too) and file:-style URIs. A
// _pragma already carried by the DSN wins for that setting — e.g. an operator
// configured _pragma=busy_timeout(30000) is respected rather than shadowed by
// our default — so each pragma is only injected when no existing _pragma with
// the same name is present.
func ensureSQLitePragmas(dsn string) string {
	if dsn == "" {
		return dsn
	}
	query := dsn
	sep := "?"
	if q := strings.IndexByte(dsn, '?'); q >= 0 {
		query = dsn[q+1:]
		sep = "&"
		if query == "" {
			// DSN already ends with "?": append straight onto the empty
			// query rather than doubling the separator.
			sep = ""
		}
	}
	var missing []string
	for _, p := range sqliteDSNPragmas {
		name := p[:strings.IndexByte(p, '(')]
		present := false
		for _, kv := range strings.Split(query, "&") {
			k, v, _ := strings.Cut(kv, "=")
			if k == "_pragma" && strings.HasPrefix(strings.ToLower(v), strings.ToLower(name)+"(") {
				present = true
				break
			}
		}
		if !present {
			missing = append(missing, "_pragma="+p)
		}
	}
	if len(missing) == 0 {
		return dsn
	}
	return dsn + sep + strings.Join(missing, "&")
}

// createSchema runs the idempotent CREATE TABLE / CREATE INDEX statements for
// the four tables. It is safe to call on an already-initialized database.
func (s *sqlStore) createSchema() error {
	// The JSON-column tables. expires_at is only on proxies (for DeleteStale
	// pushdown). The id column is TEXT PRIMARY KEY for all tables.
	stmts := []string{
		fmt.Sprintf("CREATE TABLE IF NOT EXISTS proxies (id TEXT PRIMARY KEY, data %s NOT NULL, expires_at %s)", s.jsonType, s.expiresAtType),
		fmt.Sprintf("CREATE TABLE IF NOT EXISTS sources (id TEXT PRIMARY KEY, data %s NOT NULL)", s.jsonType),
		fmt.Sprintf("CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, data %s NOT NULL)", s.jsonType),
		fmt.Sprintf("CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY, data %s NOT NULL)", s.jsonType),
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(context.Background(), q); err != nil {
			return fmt.Errorf("exec %q: %w", q, err)
		}
	}
	// Index on proxies.expires_at so DeleteStale's range scan is cheap. mysql
	// < 8.0.29 lacks CREATE INDEX IF NOT EXISTS, so for mysql we attempt the
	// plain CREATE INDEX and swallow "already exists"-style errors.
	if err := s.createIndexIfMissing("idx_proxies_expires", "proxies", "expires_at"); err != nil {
		return err
	}
	return nil
}

// createIndexIfMissing creates an index on (table, column). For sqlite and
// postgres it uses CREATE INDEX IF NOT EXISTS. For mysql (which lacks IF NOT
// EXISTS on CREATE INDEX prior to 8.0.29) it attempts the plain CREATE INDEX
// and ignores an "already exists"-style error. Any other error is returned.
func (s *sqlStore) createIndexIfMissing(name, table, column string) error {
	switch s.driver {
	case driverMySQL:
		q := fmt.Sprintf("CREATE INDEX %s ON %s (%s)", name, table, column)
		_, err := s.db.ExecContext(context.Background(), q)
		if err == nil {
			return nil
		}
		// Swallow duplicate-key-name errors (the index already exists). mysql
		// returns error 1061 "Duplicate key name". We match on the substring
		// to stay driver-version neutral.
		msg := err.Error()
		if strings.Contains(msg, "Duplicate key name") || strings.Contains(msg, "already exists") {
			return nil
		}
		return fmt.Errorf("create index %s: %w", name, err)
	default:
		q := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", name, table, column)
		if _, err := s.db.ExecContext(context.Background(), q); err != nil {
			return fmt.Errorf("create index %s: %w", name, err)
		}
		return nil
	}
}

// sqlPlaceholder returns the positional placeholder for the given 1-based
// argument position and driver: $N for sqlite/postgres, ? for mysql.
// modernc.org/sqlite accepts both forms, but we use $N so the sqlite and
// postgres code paths share the same rendered SQL. Shared by sqlStore and
// SQLTokenStore, which both carry a public driver name.
func sqlPlaceholder(driver string, pos int) string {
	if driver == driverMySQL {
		return "?"
	}
	return fmt.Sprintf("$%d", pos)
}

// sqlSetSerializable returns the dialect-specific statement that moves the
// current transaction into SERIALIZABLE isolation. It is run inside the tx
// (not on the pool) so it scopes only to the transaction.
//
// WHY a per-tx SET instead of opening the connection with a fixed isolation:
// sql.IsolationLevel SERIALIZABLE in BeginTx's TxOptions sets the isolation
// for the tx on all three drivers via database/sql, but go-sql-driver/mysql
// historically maps TxOptions.Isolation only loosely (it ignores
// sql.LevelRepeatableRead vs Snapshot distinctions and sends the default
// REPEATABLE READ). Issuing the explicit SET TRANSACTION ISOLATION LEVEL
// inside the tx after BeginTx makes the level authoritative and observable
// regardless of driver quirk, and is a no-op on sqlite (single-writer is
// already SERIALIZABLE for the write; modernc accepts the statement and
// ignores the level).
//
// WHY not "SET SESSION" or "SET GLOBAL": SESSION would leak the level to every
// subsequent statement on the pooled connection for its lifetime (poisoning
// the pool), and GLOBAL would affect every connection on the server. The
// transaction-scoped form — "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE"
// (mysql/postgres) — applies only to the current transaction. sqlite has no
// such statement; we issue a no-op "SELECT 1" so the call site stays
// dialect-neutral without a driver switch.
func sqlSetSerializable(driver string) string {
	switch driver {
	case driverMySQL, driverPostgres:
		// Must be the first statement of the transaction per the SQL standard;
		// BeginTx returns a tx with no work yet, so this qualifies.
		return "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE"
	case driverSQLite:
		// modernc.org/sqlite ignores isolation-level statements; a no-op keeps
		// the call site dialect-neutral. We do not use a PRAGMA here because
		// running a PRAGMA inside a tx is rejected on some drivers and is
		// unnecessary — sqlite is already single-writer SERIALIZABLE.
		return "SELECT 1"
	}
	return "SELECT 1"
}

// sqlUpsert renders the dialect-specific upsert statement for the given table
// and public driver name. withExpiry selects the proxies shape (id, data,
// expires_at) from the plain (id, data) shape used by sources/users/sessions.
// Package-level (rather than a sqlStore method) so SQLTokenStore reuses the
// exact same rendering for its sessions upsert instead of duplicating it.
func sqlUpsert(driver, table string, withExpiry bool) string {
	switch driver {
	case driverSQLite:
		if withExpiry {
			return fmt.Sprintf(
				"INSERT INTO %s (id, data, expires_at) VALUES ($1, $2, $3) ON CONFLICT(id) DO UPDATE SET data=excluded.data, expires_at=excluded.expires_at",
				table)
		}
		return fmt.Sprintf(
			"INSERT INTO %s (id, data) VALUES ($1, $2) ON CONFLICT(id) DO UPDATE SET data=excluded.data",
			table)
	case driverPostgres:
		if withExpiry {
			return fmt.Sprintf(
				"INSERT INTO %s (id, data, expires_at) VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET data = EXCLUDED.data, expires_at = EXCLUDED.expires_at",
				table)
		}
		return fmt.Sprintf(
			"INSERT INTO %s (id, data) VALUES ($1, $2) ON CONFLICT (id) DO UPDATE SET data = EXCLUDED.data",
			table)
	case driverMySQL:
		// DELIBERATE: the classic VALUES() upsert form, not the MySQL 8.0.19+
		// row alias (`... AS new ON DUPLICATE KEY UPDATE data = new.data`).
		// VALUES() is deprecated-but-functional in MySQL 8.0.20+ (warning only)
		// and universally supported including MariaDB, whereas the AS-new alias
		// hard-breaks MariaDB and MySQL < 8.0.19 (prepare-time syntax error,
		// storage layer unusable). Maximum compatibility wins over silencing a
		// deprecation warning.
		if withExpiry {
			return fmt.Sprintf(
				"INSERT INTO %s (id, data, expires_at) VALUES (?, ?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data), expires_at = VALUES(expires_at)",
				table)
		}
		return fmt.Sprintf(
			"INSERT INTO %s (id, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
			table)
	}
	return ""
}

// utcExpiresAt normalizes a time to UTC for the proxies.expires_at column.
// sqlite stores time.Time as Go's String() (e.g. "2030-01-01 12:00:00 +0000
// UTC" vs "2030-01-01 20:00:00 +0800 CST") and string-compares the stored text,
// so a stored +08 value and a UTC cutoff compare lexically by their zone
// suffixes rather than by instant — a proxy expiring 7h in the future can be
// incorrectly selected for deletion (or a truly-expired one missed) once the
// server's zone changes (e.g. a UTC backup restored into a +08 host). Normalizing
// to UTC on both the write (Save/BulkSave/Restore) and the query (DeleteStale)
// sides makes the string compare agree with the instant compare for all zones.
// A zero time is returned unchanged (its UTC form is still the zero time, and
// callers pass Valid:false so the column stays NULL).
func utcExpiresAt(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

// --- Proxy CRUD -----------------------------------------------------------

// Save upserts a single proxy. An empty ID is rejected, matching memStore.
func (s *sqlStore) Save(ctx context.Context, p model.Proxy) error {
	if p.ID == "" {
		return ErrEmptyProxyID
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.upsertProxy, p.ID, data, sql.NullTime{Time: utcExpiresAt(p.ExpiresAt), Valid: !p.ExpiresAt.IsZero()})
	return err
}

// BulkSave upserts many proxies in a single transaction so a partial batch
// never half-applies. If the transaction cannot be started it falls back to
// per-row execs so a driver/DSN that rejects explicit transactions still makes
// progress. That fallback trades away atomicity: rows written before a failure
// stay applied (no rollback is possible outside a transaction). The fallback
// is therefore loud rather than silent — a per-row failure surfaces wrapped
// with the underlying BeginTx error, and a fully-successful fallback run still
// reports success.
func (s *sqlStore) BulkSave(ctx context.Context, ps []model.Proxy) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		// Fall back to per-row execs. Atomicity is degraded (see above); any
		// failure here is reported with the BeginTx cause attached so the
		// degraded mode is observable instead of silently swallowed.
		begin := fmt.Errorf("BeginTx failed: %w", err)
		for _, p := range ps {
			if p.ID == "" {
				return fmt.Errorf("bulk save non-atomic per-row fallback, earlier batch rows may be applied: %w: proxy has empty ID", begin)
			}
			data, mErr := json.Marshal(p)
			if mErr != nil {
				return fmt.Errorf("bulk save non-atomic per-row fallback, earlier batch rows may be applied: %w: %w", begin, mErr)
			}
			if _, eErr := s.db.ExecContext(ctx, s.upsertProxy, p.ID, data, sql.NullTime{Time: utcExpiresAt(p.ExpiresAt), Valid: !p.ExpiresAt.IsZero()}); eErr != nil {
				return fmt.Errorf("bulk save non-atomic per-row fallback, earlier batch rows may be applied: %w: %w", begin, eErr)
			}
		}
		return nil
	}
	for _, p := range ps {
		if p.ID == "" {
			_ = tx.Rollback()
			return ErrEmptyProxyID
		}
		data, mErr := json.Marshal(p)
		if mErr != nil {
			_ = tx.Rollback()
			return mErr
		}
		if _, eErr := tx.ExecContext(ctx, s.upsertProxy, p.ID, data, sql.NullTime{Time: utcExpiresAt(p.ExpiresAt), Valid: !p.ExpiresAt.IsZero()}); eErr != nil {
			_ = tx.Rollback()
			return eErr
		}
	}
	return tx.Commit()
}

// Get reads a single proxy by ID. On a missing row it returns ErrNotFound,
// mirroring memStore/bbolt.
func (s *sqlStore) Get(ctx context.Context, id string) (model.Proxy, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, "SELECT data FROM proxies WHERE id = "+sqlPlaceholder(s.driver, 1), id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Proxy{}, ErrNotFound
	}
	if err != nil {
		return model.Proxy{}, err
	}
	var p model.Proxy
	if err := json.Unmarshal(raw, &p); err != nil {
		return model.Proxy{}, err
	}
	return p, nil
}

// List returns all proxies matching the filter, sorted by ID for determinism.
// The filter is applied Go-side via matches() so semantics are identical to
// the mem and bbolt backends (a SQL WHERE would have to re-implement every
// filter rule and would drift).
func (s *sqlStore) List(ctx context.Context, f Filter) ([]model.Proxy, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM proxies ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Proxy
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p model.Proxy
		if err := json.Unmarshal(raw, &p); err != nil {
			// Skip unparseable rows rather than aborting the whole listing,
			// matching bboltStore.List's tolerance.
			continue
		}
		if matches(p, f) {
			out = append(out, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Delete removes a proxy by ID. A missing ID is a no-op (DELETE on a missing
// row returns success).
func (s *sqlStore) Delete(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM proxies WHERE id = "+sqlPlaceholder(s.driver, 1), id)
	return err
}

// DeleteStale removes every expired proxy (expires_at non-NULL and strictly
// before the cutoff), except manually-added nodes (Source == "manual"), which
// are retained regardless of age. The expiry predicate is pushed into the
// database via the expires_at column (which is NULL when ExpiresAt is zero,
// i.e. "never expires"), so the scan only touches rows that could possibly
// expire; the manual-source exemption is applied Go-side to match memStore
// semantics. Returns the count of removed proxies.
//
// The candidate scan AND every delete run inside one write transaction,
// mirroring bboltStore.DeleteStale's single-Update shape: without it, a
// checker that re-saves a candidate node between the scan and the deletes
// (extending its ExpiresAt into the future) would lose its fresh row to an
// unconditional delete keyed on stale scan output — silent data loss. Batch
// sizes are small, so per-row Exec inside the transaction is fine and keeps
// the SQL dialect-neutral.
func (s *sqlStore) DeleteStale(ctx context.Context, before time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin stale sweep tx: %w", err)
	}
	// Select candidate rows (non-NULL expires_at < before); the manual-source
	// exemption is applied Go-side. Normalize the cutoff to UTC so the
	// string-compare against the UTC-normalized stored values agrees with the
	// instant compare (see utcExpiresAt).
	rows, err := tx.QueryContext(ctx, "SELECT id, data FROM proxies WHERE expires_at IS NOT NULL AND expires_at < "+sqlPlaceholder(s.driver, 1), before.UTC())
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	var toDelete []string
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return 0, err
		}
		var p model.Proxy
		if err := json.Unmarshal(raw, &p); err != nil {
			// Skip unparseable rows rather than aborting the sweep.
			continue
		}
		if p.Source == "manual" {
			continue
		}
		toDelete = append(toDelete, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = tx.Rollback()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	removed := 0
	for _, id := range toDelete {
		if _, err := tx.ExecContext(ctx, "DELETE FROM proxies WHERE id = "+sqlPlaceholder(s.driver, 1), id); err != nil {
			_ = tx.Rollback()
			return removed, err
		}
		removed++
	}
	if err := tx.Commit(); err != nil {
		return removed, err
	}
	return removed, nil
}

// Close releases the database handle.
func (s *sqlStore) Close() error { return s.db.Close() }

// --- Source CRUD ----------------------------------------------------------

// SaveSource upserts a source record by ID.
func (s *sqlStore) SaveSource(ctx context.Context, src Source) error {
	if src.ID == "" {
		return ErrEmptySourceID
	}
	data, err := json.Marshal(src)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.upsertSource, src.ID, data)
	return err
}

// GetSource reads a single source by ID. On a missing row it returns
// ErrSourceNotFound, mirroring memStore/bbolt.
func (s *sqlStore) GetSource(ctx context.Context, id string) (Source, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, "SELECT data FROM sources WHERE id = "+sqlPlaceholder(s.driver, 1), id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, ErrSourceNotFound
	}
	if err != nil {
		return Source{}, err
	}
	var src Source
	if err := json.Unmarshal(raw, &src); err != nil {
		return Source{}, err
	}
	return src, nil
}

// ListSources returns all sources sorted by ID for determinism.
func (s *sqlStore) ListSources(ctx context.Context) ([]Source, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM sources ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var src Source
		if err := json.Unmarshal(raw, &src); err != nil {
			continue
		}
		out = append(out, src)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DeleteSource removes a source by ID. A missing ID is a no-op.
func (s *sqlStore) DeleteSource(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sources WHERE id = "+sqlPlaceholder(s.driver, 1), id)
	return err
}

// --- User CRUD (C9 RBAC) ---------------------------------------------------

// SaveUser upserts a user record keyed by ID. Usernames are unique: a save
// that would point a second ID at an already-claimed username fails with
// ErrUsernameTaken before any write. Same-ID/same-username updates are
// allowed. The uniqueness scan is a full-table scan — the user set is small
// (a handful of operators) so an index is not warranted, mirroring memStore.
//
// The uniqueness scan AND the upsert run inside one transaction at SERIALIZABLE
// isolation: run separately (or at a weaker isolation), two pooled writers —
// including two writers in separate processes sharing the database — could
// both scan before either writes and both succeed, pointing two IDs at one
// username. SERIALIZABLE makes the scan-then-upsert sequence act as a single
// atomic operation across all three supported drivers: sqlite is already a
// single-writer (its default DEFERRED tx is SERIALIZABLE for the write), mysql
// supports SET TRANSACTION ISOLATION LEVEL SERIALIZABLE, and postgres does
// too. On mysql/postgres SERIALIZABLE may escalate to row/page locks or a
// serialization failure (SQLSTATE 40001); the latter surfaces as a retryable
// error from SaveUser, which is the correct behavior for a lost race rather
// than a silent duplicate-username commit. DELIBERATE LIMITATION: this still
// does not add a DB-level UNIQUE index on a generated column extracted from
// the JSON data, which is deliberately avoided to keep the schema portable
// across sqlite/mysql/postgres.
func (s *sqlStore) SaveUser(ctx context.Context, u User) error {
	if u.ID == "" {
		return ErrEmptyUserID
	}
	if u.Username == "" {
		return ErrEmptyUsername
	}
	data, err := json.Marshal(u)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin user-save tx: %w", err)
	}
	// SERIALIZABLE isolation closes the scan-then-upsert race across
	// processes (not just pooled writers sharing this *sql.DB): two concurrent
	// SaveUser tx in separate processes both scanning "no conflict" then both
	// upserting the same username cannot both commit under SERIALIZABLE. The
	// SET is idempotent and portable: sqlite ignores isolation-level hints
	// (its single-writer model is already SERIALIZABLE for the write), mysql
	// and postgres honor it. We run it inside the tx (not on the pool) so it
	// applies only to this transaction and does not poison the pool.
	if _, err := tx.ExecContext(ctx, sqlSetSerializable(s.driver)); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("set user-save tx serializable: %w", err)
	}
	// Enforce username uniqueness across all records except the one we are
	// about to overwrite (same ID). The scan runs inside the same transaction
	// as the write so a concurrent pooled writer cannot claim the username in
	// between. On a collision we abort without mutating, matching memStore.
	rows, err := tx.QueryContext(ctx, "SELECT id, data FROM users")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return err
		}
		if id == u.ID {
			continue
		}
		var existing User
		if err := json.Unmarshal(raw, &existing); err != nil {
			continue
		}
		if existing.Username == u.Username {
			_ = rows.Close()
			_ = tx.Rollback()
			return ErrUsernameTaken
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = tx.Rollback()
		return err
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, s.upsertUser, u.ID, data); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// GetUser reads a single user by ID. On a missing row it returns
// ErrUserNotFound, mirroring memStore/bbolt.
func (s *sqlStore) GetUser(ctx context.Context, id string) (User, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, "SELECT data FROM users WHERE id = "+sqlPlaceholder(s.driver, 1), id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, err
	}
	var u User
	if err := json.Unmarshal(raw, &u); err != nil {
		return User{}, err
	}
	return u, nil
}

// GetUserByUsername scans for the user with the given username. Returns
// ErrUserNotFound when none matches. A full-table scan is acceptable — the
// user set is small.
func (s *sqlStore) GetUserByUsername(ctx context.Context, username string) (User, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM users")
	if err != nil {
		return User{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return User{}, err
		}
		var u User
		if err := json.Unmarshal(raw, &u); err != nil {
			continue
		}
		if u.Username == username {
			return u, nil
		}
	}
	if err := rows.Err(); err != nil {
		return User{}, err
	}
	return User{}, ErrUserNotFound
}

// ListUsers returns all users sorted by ID for determinism.
func (s *sqlStore) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM users ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var u User
		if err := json.Unmarshal(raw, &u); err != nil {
			continue
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DeleteUser removes a user by ID. Deleting a non-existent user is a no-op.
func (s *sqlStore) DeleteUser(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM users WHERE id = "+sqlPlaceholder(s.driver, 1), id)
	return err
}

// --- Backup / Restore ------------------------------------------------------

// sqlSnapshot is the JSON-serializable shape of a sqlStore backup. It is
// isomorphic to memStore's memSnapshot (proxies/sources/users keyed by ID)
// with an extra sessions field carrying the raw sessionRecord JSON keyed by
// token, so snapshots are portable across the mem and SQL backends: a backup
// produced by one backend can be restored by the other.
type sqlSnapshot struct {
	Proxies  map[string]model.Proxy     `json:"proxies"`
	Sources  map[string]Source          `json:"sources"`
	Users    map[string]User            `json:"users"`
	Sessions map[string]json.RawMessage `json:"sessions,omitempty"`
}

// Backup writes a JSON snapshot of the four tables to w. proxies/sources/
// users are unmarshaled into their typed values so the snapshot shape matches
// memStore's memSnapshot (and a memStore can restore it); sessions are kept
// as raw JSON keyed by token so the sessionRecord envelope survives verbatim.
// The four reads run inside a single read transaction so a concurrent writer
// (proxy save, session issue, user update) cannot interpose a partial mutation
// between the table scans and produce a torn snapshot (e.g. a session whose
// user has already been deleted, or a proxy saved after the proxies scan but
// before the users scan). On sqlite/postgres the read transaction is a
// consistent point-in-time snapshot; on mysql it is a REPEATABLE READ snapshot.
func (s *sqlStore) Backup(ctx context.Context, w io.Writer) error {
	snap := sqlSnapshot{
		Proxies:  make(map[string]model.Proxy),
		Sources:  make(map[string]Source),
		Users:    make(map[string]User),
		Sessions: make(map[string]json.RawMessage),
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin backup tx: %w", err)
	}
	// A read-only tx would be ideal, but we only ever Query inside it; keep the
	// default isolation and Rollback at the end (no writes to commit).
	defer func() { _ = tx.Rollback() }()

	// proxies
	pRows, err := tx.QueryContext(ctx, "SELECT id, data FROM proxies")
	if err != nil {
		return err
	}
	for pRows.Next() {
		var id string
		var raw []byte
		if err := pRows.Scan(&id, &raw); err != nil {
			_ = pRows.Close()
			return err
		}
		var p model.Proxy
		if err := json.Unmarshal(raw, &p); err != nil {
			continue
		}
		snap.Proxies[id] = p
	}
	if err := pRows.Err(); err != nil {
		_ = pRows.Close()
		return err
	}
	_ = pRows.Close()

	// sources
	if err := backupTableTx(ctx, tx, "sources", func(id string, raw []byte) {
		var src Source
		if json.Unmarshal(raw, &src) == nil {
			snap.Sources[id] = src
		}
	}); err != nil {
		return err
	}

	// users
	if err := backupTableTx(ctx, tx, "users", func(id string, raw []byte) {
		var u User
		if json.Unmarshal(raw, &u) == nil {
			snap.Users[id] = u
		}
	}); err != nil {
		return err
	}

	// sessions — keep raw JSON so the sessionRecord envelope round-trips.
	if err := backupTableTx(ctx, tx, "sessions", func(id string, raw []byte) {
		// Copy raw so the map does not alias the driver's scan buffer.
		snap.Sessions[id] = append(json.RawMessage(nil), raw...)
	}); err != nil {
		return err
	}

	enc := json.NewEncoder(w)
	return enc.Encode(snap)
}

// backupTableTx scans (id, data) rows from table within tx and calls fn for
// each. It closes the rows and surfaces any row/iteration error.
func backupTableTx(ctx context.Context, tx *sql.Tx, table string, fn func(id string, raw []byte)) error {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("SELECT id, data FROM %s", table))
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		fn(id, raw)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}

// Restore replaces the live database contents from a JSON snapshot produced
// by Backup. The snapshot is decoded fully BEFORE any mutation so a malformed
// body returns an error without leaving the database half-replaced. The
// replacement runs inside a single transaction: all four tables are cleared
// then repopulated, so concurrent readers observe the swap atomically.
func (s *sqlStore) Restore(ctx context.Context, r io.Reader) error {
	var snap sqlSnapshot
	dec := json.NewDecoder(r)
	if err := dec.Decode(&snap); err != nil {
		return fmt.Errorf("decode sqlStore snapshot: %w", err)
	}
	if snap.Proxies == nil {
		snap.Proxies = make(map[string]model.Proxy)
	}
	if snap.Sources == nil {
		snap.Sources = make(map[string]Source)
	}
	if snap.Users == nil {
		snap.Users = make(map[string]User)
	}
	if snap.Sessions == nil {
		snap.Sessions = make(map[string]json.RawMessage)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Clear all four tables, then repopulate. Order does not matter since the
	// tables have no foreign keys.
	for _, t := range []string{"proxies", "sources", "users", "sessions"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+t); err != nil {
			_ = tx.Rollback()
			return err
		}
	}

	// proxies (carry expires_at).
	for id, p := range snap.Proxies {
		data, err := json.Marshal(p)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, s.upsertProxy, id, data, sql.NullTime{Time: utcExpiresAt(p.ExpiresAt), Valid: !p.ExpiresAt.IsZero()}); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	// sources.
	for id, src := range snap.Sources {
		data, err := json.Marshal(src)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, s.upsertSource, id, data); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	// users.
	for id, u := range snap.Users {
		data, err := json.Marshal(u)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, s.upsertUser, id, data); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	// sessions — raw JSON stored verbatim.
	for id, raw := range snap.Sessions {
		if _, err := tx.ExecContext(ctx, s.upsertSession, id, []byte(raw)); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// --- TokenStore accessor ---------------------------------------------------

// TokenStore returns an auth.TokenStore backed by the sessions table, sharing
// this store's *sql.DB handle. main.go uses it to persist sessions across
// restarts when the SQL backend is selected (mirroring bboltStore's DB() →
// NewBoltTokenStore path).
func (s *sqlStore) TokenStore() auth.TokenStore { return NewSQLTokenStore(s.db, s.driver) }
