// Package store provides persistence for verified proxies. The Store
// interface is backed by a bbolt database (default) and an in-memory
// implementation used by tests and benchmarks.
//
// Bucket layout: a single "proxies" bucket maps Proxy.ID → JSON-encoded Proxy.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"go.etcd.io/bbolt"

	"github.com/proxypool/proxypool/internal/model"
)

// ErrNotFound is returned by Get when no proxy has the given ID.
var ErrNotFound = errors.New("proxy not found")

// Filter narrows a List query. A zero value returns everything.
type Filter struct {
	Country string
	Scheme  string
	Alive   *bool  // pointer so nil means "any"
	Tier    string // matches model.SpeedTier via LatencyMs
}

// Store is the proxy persistence interface.
type Store interface {
	Save(ctx context.Context, p model.Proxy) error
	Get(ctx context.Context, id string) (model.Proxy, error)
	List(ctx context.Context, f Filter) ([]model.Proxy, error)
	Delete(ctx context.Context, id string) error
	BulkSave(ctx context.Context, ps []model.Proxy) error
	Close() error
}

// bboltStore persists proxies to a single BoltDB file.
type bboltStore struct {
	db     *bbolt.DB
	bucket []byte
}

// NewBoltStore opens (or creates) the bbolt database at path and ensures the
// proxies bucket exists.
func NewBoltStore(path string) (Store, error) {
	// bbolt does not create the parent directory; create it so the configured
	// store path (e.g. data/proxypool.db) works on a fresh checkout.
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
		_, err := tx.CreateBucketIfNotExists([]byte("proxies"))
		return err
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &bboltStore{db: db, bucket: []byte("proxies")}, nil
}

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

// Close releases the bbolt file handle.
func (s *bboltStore) Close() error { return s.db.Close() }

// putProxy serializes and stores a proxy under its ID.
func putProxy(b *bbolt.Bucket, p model.Proxy) error {
	if p.ID == "" {
		return fmt.Errorf("proxy has empty ID")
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
	return true
}
