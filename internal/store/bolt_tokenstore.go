// Package store (bolt_tokenstore.go) adapts the shared bbolt database to the
// auth.TokenStore interface so session tokens survive restarts. The token →
// expiry mapping lives in the "sessions" bucket created by NewBoltStore.
package store

import (
	"encoding/json"
	"errors"
	"time"

	"go.etcd.io/bbolt"
)

// ErrTokenStoreUnsupported is returned by BoltTokenStore.DeleteAll only if the
// underlying database handle is nil (misconfiguration); under normal operation
// the bucket always exists.
var ErrTokenStoreUnsupported = errors.New("bolt token store: no database")

// BoltTokenStore persists auth session tokens in a bbolt "sessions" bucket.
// It shares the *bbolt.DB opened by NewBoltStore so proxies, sources, and
// sessions live in one file. It is safe for concurrent use (bbolt serializes
// transactions).
type BoltTokenStore struct {
	db *bbolt.DB
}

// NewBoltTokenStore wraps db as a TokenStore. The "sessions" bucket must
// already exist (NewBoltStore creates it); if it does not, the first Save/Lookup
// call returns bbolt's bucket-missing error.
func NewBoltTokenStore(db *bbolt.DB) *BoltTokenStore {
	if db == nil {
		return &BoltTokenStore{}
	}
	return &BoltTokenStore{db: db}
}

// tokenRecord is the JSON envelope stored under each token key. Only the
// expiry is needed, but a small struct keeps the schema explicit and extensible.
type tokenRecord struct {
	Expiry time.Time `json:"expiry"`
}

// Save persists token → expiry, overwriting any prior value.
func (s *BoltTokenStore) Save(token string, expiry time.Time) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	data, err := json.Marshal(tokenRecord{Expiry: expiry})
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(sessionBucket)
		if b == nil {
			return ErrTokenStoreUnsupported
		}
		return b.Put([]byte(token), data)
	})
}

// Lookup returns the expiry recorded for token and whether it exists.
func (s *BoltTokenStore) Lookup(token string) (time.Time, bool) {
	if s.db == nil {
		return time.Time{}, false
	}
	var rec tokenRecord
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(sessionBucket)
		if b == nil {
			return ErrTokenStoreUnsupported
		}
		data := b.Get([]byte(token))
		if data == nil {
			return errTokenMissing
		}
		return json.Unmarshal(data, &rec)
	})
	if err != nil {
		return time.Time{}, false
	}
	return rec.Expiry, true
}

// errTokenMissing is a sentinel unexported error used to short-circuit Lookup
// when the token key is absent; it is not surfaced to callers (Lookup returns
// the zero/false pair).
var errTokenMissing = errors.New("token not found")

// Delete removes a single token. Safe to call with an unknown token.
func (s *BoltTokenStore) Delete(token string) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(sessionBucket)
		if b == nil {
			return ErrTokenStoreUnsupported
		}
		return b.Delete([]byte(token))
	})
}

// DeleteAll removes every persisted token. Used by auth.SetPassword to
// invalidate all sessions across restarts.
func (s *BoltTokenStore) DeleteAll() error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(sessionBucket)
		if b == nil {
			return ErrTokenStoreUnsupported
		}
		return b.ForEach(func(k, _ []byte) error {
			return b.Delete(k)
		})
	})
}
