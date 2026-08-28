// Package store provides persistence for verified proxies. The Store
// interface is backed by a bbolt database (default) and an in-memory
// implementation used by tests and benchmarks.
//
// Bucket layout: a single "proxies" bucket maps Proxy.ID → JSON-encoded Proxy,
// and a "sources" bucket maps Source.ID → JSON-encoded Source (config + runtime
// state) so CRUD survives restarts.
//
// A SQL backend (SQLite/MySQL/PostgreSQL) is also available via OpenSQLStore /
// Open, using a JSON-document-column schema; bbolt remains the default.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.etcd.io/bbolt"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// ErrNotFound is returned by Get when no proxy has the given ID.
var ErrNotFound = errors.New("proxy not found")

// ErrSourceNotFound is returned by GetSource when no source has the given ID.
var ErrSourceNotFound = errors.New("source not found")

// ErrEmptyProxyID is returned by Save/BulkSave when a proxy has no ID.
var ErrEmptyProxyID = errors.New("proxy has empty ID")

// ErrEmptySourceID is returned by SaveSource when a source has no ID.
var ErrEmptySourceID = errors.New("source has empty ID")

// ErrEmptyUserID is returned by SaveUser when a user has no ID.
var ErrEmptyUserID = errors.New("user has empty ID")

// ErrEmptyUsername is returned by SaveUser when a user has no username.
var ErrEmptyUsername = errors.New("user has empty username")

// Filter narrows a List query. A zero value returns everything.
type Filter struct {
	Country string
	Scheme  string
	Alive   *bool  // pointer so nil means "any"
	Tier    string // matches model.SpeedTier via LatencyMs
	// Status filters by the derived node status (healthy/pending/unavailable/
	// blacklisted/disabled). Empty means any.
	Status string
	// Region filters by the derived region label.
	Region string
	// Search is a case-insensitive substring match across host/name/source/country.
	Search string
	// Source filters by the node's originating source name (model.Proxy.Source).
	// Empty means any source.
	Source string
	// Enabled filters by the node's Enabled flag (model.Proxy.Enabled). nil
	// means any; a pointer is used so "disabled" (false) is distinct from
	// "omitted" (nil) — otherwise filtering for disabled nodes would be
	// impossible.
	Enabled *bool
	// Anonymity filters by the node's anonymity label (model.Proxy.Anonymity).
	// Empty means any.
	Anonymity string
}

// Source is a fetch source record persisted alongside its runtime state so the
// sources page (API_CONTRACT.md §4) survives restarts. The ID is a stable hash
// of name+url so re-adding the same source is idempotent.
type Source struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	URL             string    `json:"url"`
	Type            string    `json:"type"`   // subscription|manual|list|geonode|clash|base64
	Format          string    `json:"format"` // auto|base64|clash|json|raw|csv
	Enabled         bool      `json:"enabled"`
	RefreshInterval string    `json:"refresh_interval"` // e.g. "6h"
	LastRefresh     time.Time `json:"last_refresh"`
	NextRefresh     time.Time `json:"next_refresh"`
	NodeCount       int       `json:"node_count"`
	Quality         string    `json:"quality"` // excellent|good|fair|poor
	LastError       string    `json:"last_error"`
}

// Store is the proxy + source + user persistence interface.
type Store interface {
	Save(ctx context.Context, p model.Proxy) error
	Get(ctx context.Context, id string) (model.Proxy, error)
	List(ctx context.Context, f Filter) ([]model.Proxy, error)
	Delete(ctx context.Context, id string) error
	BulkSave(ctx context.Context, ps []model.Proxy) error
	Close() error
	// DeleteStale removes all proxies that have expired as of `before`. A proxy
	// expires when ExpiresAt is non-zero and strictly before `before`. Manual
	// nodes (Source == "manual") never expire and are always retained. Returns
	// the number of deleted nodes.
	DeleteStale(ctx context.Context, before time.Time) (int, error)

	// Source CRUD.
	SaveSource(ctx context.Context, s Source) error
	GetSource(ctx context.Context, id string) (Source, error)
	ListSources(ctx context.Context) ([]Source, error)
	DeleteSource(ctx context.Context, id string) error

	// User CRUD (RBAC managed accounts, C9). Embedded so every store
	// implementation — bbolt and in-memory — must provide users management.
	UserStore

	// Backup streams a full, self-contained snapshot of the store to w that
	// can be restored verbatim by Restore. For bbolt this is a raw database
	// image (a valid bbolt file written by Tx.WriteTo); for the in-memory
	// store it is a JSON document. Either format round-trips through the
	// matching Restore on the same implementation.
	Backup(ctx context.Context, w io.Writer) error
	// Restore replaces the entire live store contents with the snapshot read
	// from r, which must be a value previously produced by Backup on a
	// compatible store. The replacement is atomic from the caller's
	// perspective: after Restore returns, the live handle (and every existing
	// pointer to it) observes the restored data — the bbolt implementation
	// rebuilds in place rather than closing/reopening the handle, so callers
	// that hold the *Store (e.g. the API server) keep working.
	Restore(ctx context.Context, r io.Reader) error
}

// bboltStore persists proxies and sources to a single BoltDB file.
type bboltStore struct {
	db           *bbolt.DB
	bucket       []byte
	sourceBucket []byte
}

var _ Store = (*bboltStore)(nil)

// sessionBucket is the bbolt bucket used by BoltTokenStore to persist auth
// session tokens → expiry, so logins survive restarts. The raw *bbolt.DB is
// shared with the proxy/source buckets.
var sessionBucket = []byte("sessions")

// userBucket is the bbolt bucket mapping User.ID → JSON-encoded User (RBAC
// managed accounts, C9). Created in OpenBoltStore alongside the other buckets.
var userBucket = []byte("users")

// OpenBoltStore opens (or creates) the bbolt database at path and ensures the
// proxies and sources buckets exist.
func OpenBoltStore(path string) (Store, error) {
	// bbolt does not create the parent directory; create it so the configured
	// store path (e.g. data/astroxy.db) works on a fresh checkout.
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create store dir %s: %w", dir, err)
		}
	}
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open bbolt: %w", err)
	}
	err = db.Update(func(tx *bbolt.Tx) error {
		if _, err := tx.CreateBucketIfNotExists([]byte("proxies")); err != nil {
			return err
		}
		if _, err := tx.CreateBucketIfNotExists([]byte("sources")); err != nil {
			return err
		}
		if _, err := tx.CreateBucketIfNotExists(sessionBucket); err != nil {
			return err
		}
		if _, err := tx.CreateBucketIfNotExists(userBucket); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &bboltStore{db: db, bucket: []byte("proxies"), sourceBucket: []byte("sources")}, nil
}

// DB returns the underlying bbolt handle. It is exported so callers in other
// packages can attach additional buckets/adapters (e.g. a TokenStore) to the
// same database file rather than opening a second handle.
func (s *bboltStore) DB() *bbolt.DB { return s.db }

// TokenStore returns an auth.TokenStore backed by the sessions bbolt bucket,
// sharing this store's *bbolt.DB handle. main.go uses it to persist auth
// sessions across restarts. This decouples main.go from the concrete bbolt
// handle so non-bbolt backends can provide their own token store through the
// same interface (see sqlStore.TokenStore).
func (s *bboltStore) TokenStore() auth.TokenStore { return NewBoltTokenStore(s.db) }

// Save upserts a single proxy.
func (s *bboltStore) Save(_ context.Context, p model.Proxy) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		return putProxy(tx.Bucket(s.bucket), p)
	})
}

// BulkSave upserts many proxies in a single transaction.
func (s *bboltStore) BulkSave(_ context.Context, ps []model.Proxy) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.bucket)
		for _, p := range ps {
			if err := putProxy(b, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// Get reads a single proxy by ID.
func (s *bboltStore) Get(_ context.Context, id string) (model.Proxy, error) {
	var p model.Proxy
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.bucket)
		data := b.Get([]byte(id))
		if data == nil {
			return ErrNotFound
		}
		return json.Unmarshal(data, &p)
	})
	return p, err
}

// List returns all proxies matching the filter, sorted by ID for determinism.
func (s *bboltStore) List(_ context.Context, f Filter) ([]model.Proxy, error) {
	var out []model.Proxy
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.bucket)
		return b.ForEach(func(k, v []byte) error {
			var p model.Proxy
			if err := json.Unmarshal(v, &p); err != nil {
				return err
			}
			if matches(p, f) {
				out = append(out, p)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

// Delete removes a proxy by ID.
func (s *bboltStore) Delete(_ context.Context, id string) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(s.bucket).Delete([]byte(id))
	})
}

// IsStale reports whether p is an expired non-manual node as of before.
// A manual node (Source=="manual") never expires; a zero ExpiresAt means
// "never expires". This is the single source of truth for the stale-proxy
// predicate shared by bboltStore.DeleteStale, memStore.DeleteStale, and
// scheduler.reapExpired (which layers lease-pinned retention on top).
func IsStale(p model.Proxy, before time.Time) bool {
	return p.Source != "manual" && !p.ExpiresAt.IsZero() && p.ExpiresAt.Before(before)
}

// DeleteStale removes every expired proxy (ExpiresAt non-zero and before the
// cutoff), except manually-added nodes (Source == "manual"), which are
// retained regardless of age. The scan and all deletes run inside a single
// Update transaction; bbolt guarantees the cursor advances past a key before
// invoking the callback, so b.Delete inside ForEach is safe. Returns the count
// of removed proxies.
func (s *bboltStore) DeleteStale(_ context.Context, before time.Time) (int, error) {
	removed := 0
	err := s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.bucket)
		return b.ForEach(func(k, v []byte) error {
			var p model.Proxy
			if err := json.Unmarshal(v, &p); err != nil {
				// Skip unparseable rows rather than aborting the whole sweep.
				return nil
			}
			if !IsStale(p, before) {
				return nil
			}
			if err := b.Delete(k); err != nil {
				return err
			}
			removed++
			return nil
		})
	})
	return removed, err
}

// Close releases the bbolt file handle.
func (s *bboltStore) Close() error { return s.db.Close() }

// Backup streams a complete, self-contained bbolt database image to w via
// Tx.WriteTo. The result is a valid bbolt file: it can be copied back over the
// live database file, opened read-only by bbolt.Open, or restored in place by
// Restore. The read transaction holds a consistent snapshot, so a concurrent
// writer cannot produce a torn image. The returned byte count from WriteTo is
// discarded — callers consume the bytes via w.
func (s *bboltStore) Backup(_ context.Context, w io.Writer) error {
	return s.db.View(func(tx *bbolt.Tx) error {
		_, err := tx.WriteTo(w)
		return err
	})
}

// Restore replaces the live database contents in place from a bbolt image read
// from r. It deliberately does NOT close and reopen s.db: the live *bbolt.DB
// handle is shared with the API server, the token store, and the audit
// buffer, and closing it would leave every one of those callers holding a dead
// pointer. Instead, the uploaded image is materialized as a separate
// read-only bbolt.DB, its bucket contents are read into memory under a single
// View transaction, and a single Update transaction on the live database
// clears each known bucket and copies every key+value from the snapshot. This
// keeps the live handle valid throughout — callers holding the *Store (the
// API server, the token store) keep working. Buckets present in the live DB
// but absent from the snapshot are still cleared, so a restore never leaves
// stale records behind.
//
// The snapshot is first written to a temp file because bbolt.Open requires a
// file path (it mmaps it); streaming straight from r is not supported.
func (s *bboltStore) Restore(_ context.Context, r io.Reader) error {
	// Materialize the uploaded image to a temp file so bbolt can mmap it. The
	// temp file is removed before returning regardless of outcome.
	tmp, err := os.CreateTemp("", "astroxy-restore-*.db")
	if err != nil {
		return fmt.Errorf("create restore temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write restore temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close restore temp file: %w", err)
	}
	// Open the snapshot read-only. A bad image surfaces as a bbolt error here
	// before we touch the live database.
	srcDB, err := bbolt.Open(tmpName, 0o400, &bbolt.Options{Timeout: 2 * time.Second, ReadOnly: true})
	if err != nil {
		cleanup()
		return fmt.Errorf("open restore snapshot (not a valid bbolt image?): %w", err)
	}
	defer func() {
		_ = srcDB.Close()
		cleanup()
	}()

	// The four top-level buckets the live store manages. A snapshot produced
	// by Backup contains exactly these.
	buckets := [][]byte{s.bucket, s.sourceBucket, sessionBucket, userBucket}

	// Read every bucket's key+value from the snapshot into memory. We cannot
	// cross-read from a separate bbolt.DB handle inside the live write
	// transaction, so snapshot all bytes up front. Values are copied because
	// bbolt reuses its mmap buffers after the View transaction ends.
	type kv struct{ k, v []byte }
	snapshot := make(map[string][]kv, len(buckets))
	if err := srcDB.View(func(tx *bbolt.Tx) error {
		for _, name := range buckets {
			b := tx.Bucket(name)
			if b == nil {
				// Bucket absent from snapshot → leave the in-memory slice nil;
				// the live bucket will still be cleared below.
				continue
			}
			pairs := []kv{}
			if err := b.ForEach(func(k, v []byte) error {
				pairs = append(pairs, kv{append([]byte(nil), k...), append([]byte(nil), v...)})
				return nil
			}); err != nil {
				return err
			}
			snapshot[string(name)] = pairs
		}
		return nil
	}); err != nil {
		return fmt.Errorf("read restore snapshot: %w", err)
	}

	// Replace the live buckets: clear each, then copy the snapshot pairs in.
	return s.db.Update(func(tx *bbolt.Tx) error {
		for _, name := range buckets {
			dst := tx.Bucket(name)
			if dst == nil {
				// Should not happen — OpenBoltStore creates all four — but be
				// defensive: recreate so Restore is idempotent.
				dst, err = tx.CreateBucketIfNotExists(name)
				if err != nil {
					return err
				}
			}
			// Clear existing keys. bbolt has no "truncate"; walk and delete.
			c := dst.Cursor()
			for k, _ := c.First(); k != nil; k, _ = c.Next() {
				if err := c.Delete(); err != nil {
					return err
				}
			}
			// Copy the snapshot bucket's pairs, if any.
			for _, p := range snapshot[string(name)] {
				if err := dst.Put(p.k, p.v); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// putProxy serializes and stores a proxy under its ID.
func putProxy(b *bbolt.Bucket, p model.Proxy) error {
	if p.ID == "" {
		return ErrEmptyProxyID
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return b.Put([]byte(p.ID), data)
}

// matches reports whether p satisfies the filter.
func matches(p model.Proxy, f Filter) bool {
	if f.Country != "" && p.Country != f.Country {
		return false
	}
	if f.Scheme != "" && p.Scheme != f.Scheme {
		return false
	}
	if f.Alive != nil && p.Alive != *f.Alive {
		return false
	}
	if f.Tier != "" {
		if model.SpeedTier(p.LatencyMs) != f.Tier {
			return false
		}
	}
	if f.Status != "" && string(p.CurrentStatus()) != f.Status {
		return false
	}
	if f.Region != "" && p.Region != f.Region {
		return false
	}
	if f.Source != "" && p.Source != f.Source {
		return false
	}
	if f.Enabled != nil && p.Enabled != *f.Enabled {
		return false
	}
	if f.Anonymity != "" && p.Anonymity != f.Anonymity {
		return false
	}
	if f.Search != "" {
		needle := strings.ToLower(f.Search)
		if !strings.Contains(strings.ToLower(p.Host), needle) &&
			!strings.Contains(strings.ToLower(p.Name), needle) &&
			!strings.Contains(strings.ToLower(p.Source), needle) &&
			!strings.Contains(strings.ToLower(p.Country), needle) {
			return false
		}
	}
	return true
}

// --- Source CRUD (bbolt) ---------------------------------------------------

// SaveSource upserts a source record by ID.
func (s *bboltStore) SaveSource(_ context.Context, src Source) error {
	if src.ID == "" {
		return ErrEmptySourceID
	}
	data, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(s.sourceBucket).Put([]byte(src.ID), data)
	})
}

// GetSource reads a single source by ID.
func (s *bboltStore) GetSource(_ context.Context, id string) (Source, error) {
	var src Source
	err := s.db.View(func(tx *bbolt.Tx) error {
		data := tx.Bucket(s.sourceBucket).Get([]byte(id))
		if data == nil {
			return ErrSourceNotFound
		}
		return json.Unmarshal(data, &src)
	})
	return src, err
}

// ListSources returns all sources sorted by ID for determinism.
func (s *bboltStore) ListSources(_ context.Context) ([]Source, error) {
	var out []Source
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(s.sourceBucket).ForEach(func(_, v []byte) error {
			var src Source
			if err := json.Unmarshal(v, &src); err != nil {
				return err
			}
			out = append(out, src)
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

// DeleteSource removes a source by ID.
func (s *bboltStore) DeleteSource(_ context.Context, id string) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(s.sourceBucket).Delete([]byte(id))
	})
}

// --- User CRUD (bbolt, C9 RBAC) --------------------------------------------

// SaveUser upserts a user record keyed by User.ID. Usernames are unique: a
// save that would point a second ID at an already-claimed username fails with
// ErrUsernameTaken before any write. A save that keeps the same ID and same
// username (e.g. a role/2FA update) is allowed.
func (s *bboltStore) SaveUser(_ context.Context, u User) error {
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
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(userBucket)
		// Enforce username uniqueness across all records except the one we
		// are about to overwrite (same ID).
		if dup := findUserByUsername(b, u.Username); dup != "" && dup != u.ID {
			return ErrUsernameTaken
		}
		return b.Put([]byte(u.ID), data)
	})
}

// GetUser reads a single user by ID.
func (s *bboltStore) GetUser(_ context.Context, id string) (User, error) {
	var u User
	err := s.db.View(func(tx *bbolt.Tx) error {
		data := tx.Bucket(userBucket).Get([]byte(id))
		if data == nil {
			return ErrUserNotFound
		}
		return json.Unmarshal(data, &u)
	})
	return u, err
}

// GetUserByUsername scans for the user with the given username. Returns
// ErrUserNotFound when none matches.
func (s *bboltStore) GetUserByUsername(_ context.Context, username string) (User, error) {
	var u User
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(userBucket)
		id := findUserByUsername(b, username)
		if id == "" {
			return ErrUserNotFound
		}
		data := b.Get([]byte(id))
		return json.Unmarshal(data, &u)
	})
	return u, err
}

// ListUsers returns all users sorted by ID for determinism.
func (s *bboltStore) ListUsers(_ context.Context) ([]User, error) {
	var out []User
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(userBucket).ForEach(func(_, v []byte) error {
			var u User
			if err := json.Unmarshal(v, &u); err != nil {
				return err
			}
			out = append(out, u)
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

// DeleteUser removes a user by ID. Deleting a non-existent user is a no-op
// (bbolt bucket.Delete on a missing key returns nil).
func (s *bboltStore) DeleteUser(_ context.Context, id string) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(userBucket).Delete([]byte(id))
	})
}

// findUserByUsername scans the users bucket for an ID whose decoded User has
// the given username, returning the matching ID or "". Scanning is acceptable
// here — the users set is small (a handful of operators), so an index bucket
// is not warranted. The scan runs inside the caller's transaction so the read
// is consistent with the write that follows.
func findUserByUsername(b *bbolt.Bucket, username string) string {
	var matchID string
	_ = b.ForEach(func(k, v []byte) error {
		var u User
		if json.Unmarshal(v, &u) == nil && u.Username == username {
			matchID = string(k)
			return errStop // sentinel to short-circuit ForEach
		}
		return nil
	})
	return matchID
}

// errStop is a sentinel returned by findUserByUsername's ForEach callback to
// short-circuit the scan once the username match is found. ForEach surfaces it
// as the error result of the walk; the caller ignores it.
var errStop = errors.New("stop")
