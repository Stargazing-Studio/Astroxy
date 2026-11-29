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
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// ErrNotFound is returned by Get when no proxy has the given ID.
var ErrNotFound = errors.New("proxy not found")

// ErrSourceNotFound is returned by GetSource when no source has the given ID.
var ErrSourceNotFound = errors.New("source not found")

var ErrSourceConflict = errors.New("source configuration already exists")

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
	Source   string
	SourceID string
	// Enabled filters by the node's Enabled flag (model.Proxy.Enabled). nil
	// means any; a pointer is used so "disabled" (false) is distinct from
	// "omitted" (nil) — otherwise filtering for disabled nodes would be
	// impossible.
	Enabled *bool
	// Anonymity filters by the node's anonymity label (model.Proxy.Anonymity).
	// Empty means any.
	Anonymity string
}

// Source persists configuration and runtime state; ID is derived from name and URL.
type Source struct {
	Asset             model.AssetMetadata `json:"asset,omitempty"`
	ExtractRegex      string              `json:"extract_regex,omitempty"`
	LastYield         SourceYield         `json:"last_yield"`
	AssociatedCount   int                 `json:"associated_count"`
	HighQualityCount  int                 `json:"high_quality_count"`
	ScoredCount       int                 `json:"scored_count"`
	ConsecutiveErrors int                 `json:"consecutive_errors"`
	QualityUpdatedAt  time.Time           `json:"quality_updated_at"`
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	URL               string              `json:"url"`
	Type              string              `json:"type"`   // subscription|manual|list|geonode|clash|base64
	Format            string              `json:"format"` // auto|base64|clash|json|raw|csv
	// Scheme is the default proxy scheme for type-less listparser entries
	// (e.g. "socks5"). Empty falls back to the adapter default (http). It is
	// persisted so a socks-only source survives the store→config round trip;
	// without it every list source is re-labeled http and SOCKS endpoints are
	// dialed as HTTP proxies.
	Scheme string `json:"scheme"`
	// TimeoutS bounds a single fetch of this source in seconds; <=0 means the
	// Manager applies defaultSourceTimeout. Persisted for the same reason.
	TimeoutS        int       `json:"timeout_s"`
	Enabled         bool      `json:"enabled"`
	RefreshInterval string    `json:"refresh_interval"` // e.g. "6h"
	LastRefresh     time.Time `json:"last_refresh"`
	NextRefresh     time.Time `json:"next_refresh"`
	NodeCount       int       `json:"node_count"`
	CheckedCount    int       `json:"checked_count"`
	HealthyCount    int       `json:"healthy_count"`
	Quality         string    `json:"quality"` // excellent|good|fair|poor
	LastError       string    `json:"last_error"`
}

func (s Source) EffectiveRefreshInterval(fallback time.Duration) time.Duration {
	if d, err := time.ParseDuration(s.RefreshInterval); err == nil && d > 0 {
		return d
	}
	if fallback > 0 {
		return fallback
	}
	return 6 * time.Hour
}

// Store is the proxy + source + user persistence interface.
type Store interface {
	ProbeStore
	RetirementStore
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
	InitSources(ctx context.Context, sources []Source) error
	SaveSource(ctx context.Context, s Source) error
	UpdateSource(ctx context.Context, id string, update func(*Source) error) error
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

// The JSON snapshot wire format shared by the memory and SQL backends. Backup
// emits an envelope carrying a format marker and a version, followed by the
// four ID-keyed collections. Restore checks the marker/version and the required
// collections BEFORE touching live state, so an unrelated JSON document (or a
// truncated one) is rejected instead of silently clearing the database.
const (
	// snapshotFormat is the fixed marker every Astroxy JSON backup carries.
	snapshotFormat = "astroxy"
	// snapshotVersion identifies the current envelope layout. Bump it when the
	// on-disk shape changes incompatibly; Restore rejects any other value.
	snapshotVersion = 1
)

// storeSnapshot is the JSON wire form shared by memStore and sqlStore backups,
// so a snapshot produced by one backend restores into the other. Proxies,
// Sources, and Users are required: Backup always emits them (as at least "{}"),
// so a nil map after decode means the document did not carry that collection.
// Sessions is optional — the memory backend has no session table and omits it
// — and is kept as raw JSON keyed by token so the sessionRecord envelope
// round-trips verbatim.
type storeSnapshot struct {
	Format   string                     `json:"format"`
	Version  int                        `json:"version"`
	Proxies  map[string]model.Proxy     `json:"proxies"`
	Sources  map[string]Source          `json:"sources"`
	Users    map[string]User            `json:"users"`
	Sessions map[string]json.RawMessage `json:"sessions,omitempty"`
	Probes   map[string]json.RawMessage `json:"probes,omitempty"`
	Retired  map[string]Retirement      `json:"retired,omitempty"`
}

// decodeSnapshot is the single gate every JSON Restore runs before mutating
// live state. It accepts two document shapes and rejects everything else:
//
//   - Envelope (current): carries format:"astroxy" and version:1. The marker
//     must match exactly and the version must be current, else the document is
//     rejected — this is the R15 protection against an unrelated JSON body
//     (e.g. {"description":"..."}) silently wiping the store.
//   - Legacy (pre-envelope): no format and no version field. Backups written
//     before the envelope was introduced are structurally identical minus those
//     two fields, so they are still accepted for upgrade compatibility.
//
// The legacy discriminator is that the document must carry ALL THREE required
// top-level collections (proxies/sources/users) as objects AND every decoded
// record must be stored under its own ID. A genuine Backup always emits those
// three maps (even an empty store emits "{}" for each), so every real legacy
// backup passes while an unrelated document — which has none of them — fails.
// A document carrying a version stamp but no format marker, or collections of
// the wrong shape, is likewise rejected. All errors are returned before the
// caller touches its store, so a rejected document leaves the existing data
// intact.
func decodeSnapshot(r io.Reader) (storeSnapshot, error) {
	var snap storeSnapshot
	decoder := json.NewDecoder(r)
	if err := decoder.Decode(&snap); err != nil {
		return storeSnapshot{}, fmt.Errorf("decode snapshot: %w", err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return storeSnapshot{}, fmt.Errorf("invalid snapshot: multiple JSON documents")
		}
		return storeSnapshot{}, fmt.Errorf("read snapshot end: %w", err)
	}
	switch {
	case snap.Format != "":
		// Current envelope: an explicit marker must be ours and current.
		if snap.Format != snapshotFormat {
			return storeSnapshot{}, fmt.Errorf("not an Astroxy backup: invalid format marker %q", snap.Format)
		}
		if snap.Version != snapshotVersion {
			return storeSnapshot{}, fmt.Errorf("unsupported Astroxy backup version %d (want %d)", snap.Version, snapshotVersion)
		}
	case snap.Version != 0:
		// A version stamp with no format marker is not a shape Backup ever
		// produced, so it is not ours.
		return storeSnapshot{}, fmt.Errorf("not an Astroxy backup: version %d without a format marker", snap.Version)
	}
	if snap.Proxies == nil || snap.Sources == nil || snap.Users == nil {
		return storeSnapshot{}, fmt.Errorf(
			"not an Astroxy backup: required collections missing (proxies present=%t, sources present=%t, users present=%t)",
			snap.Proxies != nil, snap.Sources != nil, snap.Users != nil)
	}
	if err := validateSnapshotKeys(snap); err != nil {
		return storeSnapshot{}, err
	}
	return snap, nil
}

// validateSnapshotKeys rejects a snapshot whose map key does not match the
// decoded record's own ID (or an empty key), and requires every session entry
// to be a JSON object under a non-empty token. A mismatch means the document
// was not produced by Backup or is corrupt, so importing it would silently
// re-key records; rejecting is safer.
func validateSnapshotKeys(snap storeSnapshot) error {
	for k, v := range snap.Retired {
		if k == "" || v.Until.IsZero() {
			return errors.New("invalid retirement snapshot record")
		}
	}
	for k, v := range snap.Probes {
		if k == "" || !json.Valid(v) {
			return errors.New("invalid probe snapshot record")
		}
	}
	for id, p := range snap.Proxies {
		if id == "" || p.ID != id {
			return fmt.Errorf("invalid snapshot: proxy key %q does not match record ID %q", id, p.ID)
		}
	}
	for id, src := range snap.Sources {
		if id == "" || src.ID != id {
			return fmt.Errorf("invalid snapshot: source key %q does not match record ID %q", id, src.ID)
		}
	}
	for id, u := range snap.Users {
		if id == "" || u.ID != id {
			return fmt.Errorf("invalid snapshot: user key %q does not match record ID %q", id, u.ID)
		}
	}
	for token, raw := range snap.Sessions {
		if token == "" {
			return fmt.Errorf("invalid snapshot: session with empty token")
		}
		if err := validateSnapshotSession(raw); err != nil {
			return err
		}
	}
	return nil
}

func validateSnapshotSession(raw []byte) error {
	var record map[string]json.RawMessage
	if err := json.Unmarshal(raw, &record); err != nil {
		return fmt.Errorf("invalid snapshot: session is not a JSON object: %w", err)
	}
	if record == nil {
		return errors.New("invalid snapshot: session is null")
	}
	return nil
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

var metadataBucket = []byte("metadata")

const sourcesInitializedKey = "sources_initialized"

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

// ProxyVersion changes on every committed write, including backup restores.
func (s *bboltStore) ProxyVersion(ctx context.Context) (uint64, error) {
	var version uint64
	err := s.db.View(func(tx *bbolt.Tx) error {
		version = uint64(tx.ID())
		return ctx.Err()
	})
	return version, err
}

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
	return !p.Retained && !p.UserManaged && p.Source != "manual" && !p.ExpiresAt.IsZero() && p.ExpiresAt.Before(before)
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

// Restore validates the uploaded image before replacing the live buckets.
func (s *bboltStore) Restore(ctx context.Context, r io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "astroxy-restore-*.db")
	if err != nil {
		return fmt.Errorf("create restore temp file: %w", err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		return fmt.Errorf("write restore temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close restore temp file: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	srcDB, err := bbolt.Open(tmp.Name(), 0o400, &bbolt.Options{Timeout: 2 * time.Second, ReadOnly: true})
	if err != nil {
		return fmt.Errorf("open restore snapshot: %w", err)
	}
	defer srcDB.Close()
	buckets := [][]byte{s.bucket, s.sourceBucket, sessionBucket, userBucket, probeBucket, retirementBucket}
	return srcDB.View(func(src *bbolt.Tx) error {
		var validator boltSnapshotValidator
		for _, name := range buckets {
			bucket := src.Bucket(name)
			if bucket == nil && (string(name) == string(probeBucket) || string(name) == string(retirementBucket)) {
				continue
			}
			if bucket == nil {
				return fmt.Errorf("not an Astroxy backup: missing bucket %q", name)
			}
			if err := bucket.ForEach(func(k, v []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				return validator.validateRecord(string(name), k, v)
			}); err != nil {
				return fmt.Errorf("validate restore snapshot: %w", err)
			}
		}
		// The separate source transaction keeps mmap values valid through commit.
		return s.db.Update(func(dst *bbolt.Tx) error {
			for _, name := range buckets {
				if err := ctx.Err(); err != nil {
					return err
				}
				if dst.Bucket(name) != nil {
					if err := dst.DeleteBucket(name); err != nil {
						return err
					}
				}
				bucket, err := dst.CreateBucket(name)
				if err != nil {
					return err
				}
				// Source keys are sorted; pack the rebuilt tree densely.
				bucket.FillPercent = 0.9
				if src.Bucket(name) == nil {
					continue
				}
				if err := src.Bucket(name).ForEach(func(k, v []byte) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return bucket.Put(k, v)
				}); err != nil {
					return err
				}
			}
			metadata, err := dst.CreateBucketIfNotExists(metadataBucket)
			if err != nil {
				return err
			}
			if err := metadata.Put([]byte(sourcesInitializedKey), []byte("true")); err != nil {
				return err
			}
			return ctx.Err()
		})
	})
}

type boltSnapshotValidator struct {
	proxy  model.Proxy
	source Source
	user   User
}

func (v *boltSnapshotValidator) validateRecord(bucket string, key, data []byte) error {
	if len(key) == 0 || len(data) == 0 {
		return fmt.Errorf("invalid snapshot: %s contains an empty record or nested bucket", bucket)
	}
	var id string
	switch bucket {
	case "retired_nodes":
		var r Retirement
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		if r.Until.IsZero() {
			return errors.New("invalid retirement snapshot record")
		}
		return nil
	case "probe_data":
		if !json.Valid(data) {
			return errors.New("invalid probe snapshot record")
		}
		return nil
	case "proxies":
		v.proxy = model.Proxy{}
		if err := json.Unmarshal(data, &v.proxy); err != nil {
			return fmt.Errorf("invalid proxy record: %w", err)
		}
		id = v.proxy.ID
	case "sources":
		v.source = Source{}
		if err := json.Unmarshal(data, &v.source); err != nil {
			return fmt.Errorf("invalid source record: %w", err)
		}
		id = v.source.ID
	case "users":
		v.user = User{}
		if err := json.Unmarshal(data, &v.user); err != nil {
			return fmt.Errorf("invalid user record: %w", err)
		}
		id = v.user.ID
	case "sessions":
		return validateSnapshotSession(data)
	}
	if id != string(key) {
		return fmt.Errorf("invalid snapshot: %s key %q does not match record ID %q", bucket, key, id)
	}
	return nil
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
func (f Filter) Matches(p model.Proxy) bool { return matches(p, f) }

func matches(p model.Proxy, f Filter) bool {
	if f.Country != "" {
		country := p.Country
		if country == "" {
			country = "unknown"
		}
		if !strings.EqualFold(country, f.Country) {
			return false
		}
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
	if f.Region != "" {
		region := p.Region
		if region == "" {
			region = geo.RegionOf(p.Country)
		}
		if region != f.Region {
			return false
		}
	}
	if f.Source != "" && p.Source != f.Source {
		return false
	}
	if f.SourceID != "" && !p.DiscoveredBy(f.SourceID) {
		return false
	}
	if f.Enabled != nil && p.Enabled != *f.Enabled {
		return false
	}
	if f.Anonymity != "" && p.AnonymityOrUnknown() != f.Anonymity {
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

// InitSources seeds once; an initialized empty list stays empty across restarts.
func (s *bboltStore) InitSources(_ context.Context, sources []Source) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		metadata, err := tx.CreateBucketIfNotExists(metadataBucket)
		if err != nil {
			return err
		}
		if metadata.Get([]byte(sourcesInitializedKey)) != nil {
			return nil
		}
		b := tx.Bucket(s.sourceBucket)
		if b.Stats().KeyN == 0 {
			for _, src := range sources {
				if src.ID == "" {
					return ErrEmptySourceID
				}
				data, err := json.Marshal(src)
				if err != nil {
					return err
				}
				if err := b.Put([]byte(src.ID), data); err != nil {
					return err
				}
			}
		}
		return metadata.Put([]byte(sourcesInitializedKey), []byte("true"))
	})
}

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

// UpdateSource modifies an existing source atomically, including identity changes.
func (s *bboltStore) UpdateSource(_ context.Context, id string, update func(*Source) error) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.sourceBucket)
		data := b.Get([]byte(id))
		if data == nil {
			return ErrSourceNotFound
		}
		var src Source
		if err := json.Unmarshal(data, &src); err != nil {
			return err
		}
		oldName := src.Name
		if err := update(&src); err != nil {
			return err
		}
		if src.ID == "" {
			return ErrEmptySourceID
		}
		if src.ID != id && b.Get([]byte(src.ID)) != nil {
			return ErrSourceConflict
		}
		if src.ID != id || src.Name != oldName {
			var changed []model.Proxy
			if err := tx.Bucket(s.bucket).ForEach(func(_, raw []byte) error {
				var proxy model.Proxy
				if err := json.Unmarshal(raw, &proxy); err != nil {
					return err
				}
				if proxy.DiscoveredBy(id) {
					proxy.RenameDiscovery(id, src.ID, src.Name)
					changed = append(changed, proxy)
				}
				return nil
			}); err != nil {
				return err
			}
			for _, proxy := range changed {
				if err := putProxy(tx.Bucket(s.bucket), proxy); err != nil {
					return err
				}
			}
		}
		data, err := json.Marshal(src)
		if err != nil {
			return err
		}
		if err := b.Put([]byte(src.ID), data); err != nil {
			return err
		}
		if src.ID != id {
			return b.Delete([]byte(id))
		}
		return nil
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
