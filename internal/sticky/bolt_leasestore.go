// Package sticky (bolt_leasestore.go) provides a bbolt-backed LeaseStore so
// lease snapshots survive process restarts. It lives in the sticky package
// (not the store package) to keep the persistence contract local to the
// sticky kernel — store.go stays the proxy/source/session store, and the
// lease store does not need to reach into model.Proxy or auth. The sticky
// package already imports only the standard library; this file adds the
// single external dependency the rest of the project already uses
// (go.etcd.io/bbolt, in go.mod since the SQL-store work), so go.mod stays
// untouched.
//
// The on-disk shape mirrors BoltTokenStore: one bbolt bucket ("leases"),
// key = account, value = json.Marshal(Lease). SaveLeases is a full-snapshot
// replace (DeleteBucket + CreateBucket + batch Put inside one Update tx) so a
// crash mid-save never leaves a partial mix of old and new leases — the
// transaction either commits the whole new snapshot or rolls back to the
// previous one. LoadLeases is a single View tx with ForEach + Unmarshal.
package sticky

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.etcd.io/bbolt"
)

// leasesBucket is the single bbolt bucket used by BoltLeaseStore. It maps
// account (string) -> JSON-encoded Lease. The bucket is created in
// OpenBoltLeaseStore and recreated on every SaveLeases (full-snapshot replace).
var leasesBucket = []byte("leases")

// ErrLeaseStoreClosed is returned by SaveLeases/LoadLeases/SaveDirtyLeases
// after Close has been called on the store.
var ErrLeaseStoreClosed = errors.New("sticky: lease store closed")

// ErrEmptyLeaseStorePath is returned by OpenBoltLeaseStore when path is "".
var ErrEmptyLeaseStorePath = errors.New("sticky: empty lease store path")

// BoltLeaseStore is a LeaseStore backed by a single bbolt file. It owns the
// *bbolt.DB handle it opens and closes it in Close. It is safe for concurrent
// use: bbolt serializes transactions, so concurrent SaveLeases/LoadLeases
// calls are ordered by bbolt's internal lock.
//
// The store does not keep an in-memory cache; every SaveLeases/LoadLeases
// hits the file. Lease volumes are expected to be in the low thousands (one
// per sticky account), so the I/O cost is negligible compared to the proxy
// store, and the simplicity of stateless read/write is worth it.
type BoltLeaseStore struct {
	db       *bbolt.DB
	bucket   []byte
	borrowed bool
}

func (s *BoltLeaseStore) Scoped(name string) LeaseStore {
	return &BoltLeaseStore{db: s.db, bucket: []byte("leases/profile/" + name), borrowed: true}
}

func (s *BoltLeaseStore) ScopedIdentity(id, legacy string) (LeaseStore, error) {
	next := s.Scoped(id).(*BoltLeaseStore)
	err := s.db.Update(func(tx *bbolt.Tx) error {
		if tx.Bucket(next.bucketName()) != nil {
			return nil
		}
		bucket, err := tx.CreateBucket(next.bucketName())
		if err != nil {
			return err
		}
		if legacy == "" {
			return nil
		}
		old := tx.Bucket([]byte("leases/profile/" + legacy))
		if old == nil {
			return nil
		}
		return old.ForEach(func(k, v []byte) error { return bucket.Put(k, v) })
	})
	return next, err
}

func (s *BoltLeaseStore) bucketName() []byte {
	if len(s.bucket) > 0 {
		return s.bucket
	}
	return leasesBucket
}

// OpenBoltLeaseStore opens (or creates) the bbolt database at path and ensures
// the leases bucket exists. The parent directory is created if missing so a
// fresh data dir (e.g. data/leases.db on a new checkout) works without a
// preflight mkdir. The returned store must be closed with Close when the
// caller is done (e.g. on shutdown).
//
// path must be non-empty. An empty path is an error rather than silently
// falling back to a temp file, because the caller (the integration layer)
// is the only one that knows the right place for state.
func OpenBoltLeaseStore(path string) (*BoltLeaseStore, error) {
	if path == "" {
		return nil, ErrEmptyLeaseStorePath
	}
	// bbolt does not create the parent directory; mirror OpenBoltStore so a
	// configured path like data/leases.db works on a fresh checkout.
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("sticky: create lease store dir %s: %w", dir, err)
		}
	}
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		return nil, fmt.Errorf("sticky: open bbolt lease store: %w", err)
	}
	err = db.Update(func(tx *bbolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(leasesBucket)
		return err
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("sticky: create leases bucket: %w", err)
	}
	return &BoltLeaseStore{db: db}, nil
}

// Close closes the underlying bbolt handle. It is safe to call multiple
// times; subsequent calls return nil (bbolt.Close on a closed db is a no-op).
// After Close, SaveLeases/LoadLeases return an error.
func (s *BoltLeaseStore) Close() error {
	if s != nil && s.borrowed {
		return nil
	}
	if s == nil || s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// SaveLeases replaces the entire persisted lease set with leases in one
// transaction. The bucket is dropped and recreated so the new snapshot fully
// replaces the old one (no stale keys survive from a prior snapshot). An
// empty (or nil) slice leaves an empty bucket, which LoadLeases reads back
// as an empty slice.
//
// Each lease is keyed by l.Account (stamped by LeaseTable.allLeasesWithAccounts
// before Persist calls this). A lease with an empty Account is skipped: it
// cannot be keyed, and LoadLeases would have no way to rebuild the map entry
// for it. This matches Restore's account check.
func (s *BoltLeaseStore) SaveLeases(_ context.Context, leases []Lease) error {
	if s == nil || s.db == nil {
		return ErrLeaseStoreClosed
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		// Full-snapshot replace: drop the bucket and recreate it so no stale
		// keys from the previous snapshot survive. DeleteBucket returns
		// bbolt.ErrBucketNotFound when the bucket is absent, which we ignore.
		_ = tx.DeleteBucket(s.bucketName())
		b, err := tx.CreateBucket(s.bucketName())
		if err != nil {
			return fmt.Errorf("recreate leases bucket: %w", err)
		}
		for _, l := range leases {
			if l.Account == "" {
				continue
			}
			data, err := json.Marshal(l)
			if err != nil {
				// A marshal failure on one lease aborts the whole snapshot,
				// which rolls back the transaction: the previous snapshot is
				// preserved. Lease is a plain struct of ints and strings, so
				// this should never happen in practice.
				return fmt.Errorf("marshal lease for account %q: %w", l.Account, err)
			}
			if err := b.Put([]byte(l.Account), data); err != nil {
				return fmt.Errorf("put lease for account %q: %w", l.Account, err)
			}
		}
		return nil
	})
}

// LoadLeases returns every persisted lease. The order is unspecified (bbolt
// ForEach iterates in key order, but callers must not depend on it —
// sync.Map.Range is unordered). A missing or empty bucket returns an empty
// (non-nil) slice and no error, matching the LeaseStore contract.
//
// A lease that fails to unmarshal is skipped: a corrupt row does not prevent
// the rest of the snapshot from loading. Restore then drops any expired
// leases, so a stale corrupt row cannot pin an IP counter forever.
func (s *BoltLeaseStore) LoadLeases(_ context.Context) ([]Lease, error) {
	if s == nil || s.db == nil {
		return nil, ErrLeaseStoreClosed
	}
	out := make([]Lease, 0)
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.bucketName())
		if b == nil {
			// The bucket should exist (OpenBoltLeaseStore creates it), but a
			// missing bucket is not an error — it just means no leases.
			return nil
		}
		return b.ForEach(func(_ []byte, v []byte) error {
			var l Lease
			if err := json.Unmarshal(v, &l); err != nil {
				// Skip a corrupt row rather than aborting the whole load.
				return nil
			}
			out = append(out, l)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SaveDirtyLeases applies an incremental change set to the leases bucket in a
// single transaction: each upsert is Put by its Account key, each delete key is
// Delete'd. The bucket is NOT dropped first (unlike SaveLeases), so keys not
// mentioned survive. An upsert with an empty Account is skipped (it cannot be
// keyed, matching SaveLeases). A delete for a missing key is a no-op in bbolt.
//
// A marshal error on one upsert aborts the transaction and rolls back the whole
// change set, leaving the previous on-disk state intact — same atomicity
// guarantee as SaveLeases.
func (s *BoltLeaseStore) SaveDirtyLeases(_ context.Context, upserts []Lease, deletes []string) error {
	if s == nil || s.db == nil {
		return ErrLeaseStoreClosed
	}
	if len(upserts) == 0 && len(deletes) == 0 {
		return nil
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(s.bucketName())
		if err != nil {
			return fmt.Errorf("ensure leases bucket: %w", err)
		}
		for _, l := range upserts {
			if l.Account == "" {
				continue
			}
			data, err := json.Marshal(l)
			if err != nil {
				return fmt.Errorf("marshal dirty lease for account %q: %w", l.Account, err)
			}
			if err := b.Put([]byte(l.Account), data); err != nil {
				return fmt.Errorf("put dirty lease for account %q: %w", l.Account, err)
			}
		}
		for _, acct := range deletes {
			if acct == "" {
				continue
			}
			if err := b.Delete([]byte(acct)); err != nil {
				return fmt.Errorf("delete dirty lease for account %q: %w", acct, err)
			}
		}
		return nil
	})
}

// Compile-time check: BoltLeaseStore satisfies the LeaseStore interface.
var _ LeaseStore = (*BoltLeaseStore)(nil)
