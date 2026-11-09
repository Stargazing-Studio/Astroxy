// Package store (bolt_tokenstore.go) adapts the shared bbolt database to the
// auth.TokenStore + auth.SessionStore interfaces so session tokens (and, under
// RBAC, their bound username + role) survive restarts. The token → record
// mapping lives in the "sessions" bucket created by OpenBoltStore.
package store

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"go.etcd.io/bbolt"
)

// ErrTokenStoreUnsupported is returned by the token stores when the underlying
// database handle is nil (misconfiguration): BoltTokenStore additionally
// returns it when the "sessions" bucket/table is missing. Under normal
// operation neither occurs — the bucket exists from OpenBoltStore and the SQL
// token store shares a live *sql.DB. The message is deliberately backend-
// neutral because both BoltTokenStore and SQLTokenStore return it.
var ErrTokenStoreUnsupported = errors.New("token store: underlying database unavailable")

// BoltTokenStore persists auth session tokens in a bbolt "sessions" bucket.
// It shares the *bbolt.DB opened by OpenBoltStore so proxies, sources, and
// sessions live in one file. It is safe for concurrent use (bbolt serializes
// transactions).
//
// BoltTokenStore implements both auth.TokenStore (validity-only, for the
// legacy password-only path and the in-memory test helper) and auth.SessionStore
// (full identity, for RBAC). auth.New upgrades to SessionStore via a type
// assertion when it is available, so a restart re-establishes the username +
// role on the live token without forcing a re-login.
type BoltTokenStore struct {
	db *bbolt.DB
}

var (
	_ auth.TokenStore   = (*BoltTokenStore)(nil)
	_ auth.SessionStore = (*BoltTokenStore)(nil)
)

// NewBoltTokenStore wraps db as a TokenStore/SessionStore. The "sessions"
// bucket must already exist (OpenBoltStore creates it); if it does not, the
// first Save/Lookup call returns bbolt's bucket-missing error.
func NewBoltTokenStore(db *bbolt.DB) *BoltTokenStore {
	if db == nil {
		return &BoltTokenStore{}
	}
	return &BoltTokenStore{db: db}
}

// sessionRecord is the JSON envelope stored under each token key. Expiry is
// always present; Username + Role are populated by the SessionStore path (RBAC)
// and left empty by the validity-only TokenStore path, so a record written by
// either path deserializes cleanly for the other (Lookup reads only Expiry,
// LookupSession reads the full struct).
type sessionRecord struct {
	Expiry      time.Time `json:"expiry"`
	Username    string    `json:"username,omitempty"`
	Role        string    `json:"role,omitempty"`
	Bootstrap   bool      `json:"bootstrap,omitempty"`
	UserVersion string    `json:"user_version,omitempty"`
}

// Save persists token → expiry (validity-only), overwriting any prior value.
// Under RBAC the SessionStore path (SaveSession) is preferred because it also
// carries the identity; both write the same bucket+key, so the richer record
// wins when both are issued for the same token.
func (s *BoltTokenStore) Save(token string, expiry time.Time) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	data, err := json.Marshal(sessionRecord{Expiry: expiry})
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

// Lookup returns the expiry recorded for token and whether it exists. It reads
// only the Expiry field, so it works for records written by either Save or
// SaveSession.
func (s *BoltTokenStore) Lookup(token string) (time.Time, bool) {
	if s.db == nil {
		return time.Time{}, false
	}
	var rec sessionRecord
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

// --- SessionStore (RBAC full-identity persistence) -------------------------

// SaveSession persists the full session (token → identity + expiry). It
// overwrites any validity-only record written by Save, so the richer record
// (carrying username + role) is the one that survives.
func (s *BoltTokenStore) SaveSession(token string, info auth.SessionInfo) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	data, err := json.Marshal(sessionRecord{
		Expiry:      info.Expiry,
		Username:    info.Username,
		Role:        info.Role,
		Bootstrap:   info.Bootstrap,
		UserVersion: info.UserVersion,
	})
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

// LookupSession returns the full session info for token. Records written by
// the validity-only Save path have empty Username/Role; such a token still
// validates (its Expiry is intact) but carries no identity, so the RBAC
// middleware treats it as the bootstrap admin — matching the legacy behavior
// where a password-only session is the admin.
func (s *BoltTokenStore) LookupSession(token string) (auth.SessionInfo, bool) {
	if s.db == nil {
		return auth.SessionInfo{}, false
	}
	var rec sessionRecord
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
		return auth.SessionInfo{}, false
	}
	return auth.SessionInfo{Expiry: rec.Expiry, Username: rec.Username, Role: rec.Role, Bootstrap: rec.Bootstrap, UserVersion: rec.UserVersion}, true
}

// DeleteSession removes a single session. Safe to call with an unknown token.
func (s *BoltTokenStore) DeleteSession(token string) error {
	return s.Delete(token) // same bucket + key
}

// DeleteAllSessions removes every persisted session. Used by auth.SetPassword
// to invalidate all RBAC sessions across restarts.
func (s *BoltTokenStore) DeleteAllSessions() error {
	return s.DeleteAll() // same bucket
}

// DeleteSessionsByUsername removes every persisted session whose bound username
// matches. It iterates the session bucket, unmarshals each record, and deletes
// the ones whose Username equals the given value. Used by
// auth.InvalidateUserSessions to revoke a single user's persisted sessions
// (e.g. after a password change) without affecting other users. Safe to call
// with an unknown username (a no-op). A nil db yields ErrTokenStoreUnsupported,
// matching the other methods.
func (s *BoltTokenStore) DeleteSessionsByUsername(username string) error {
	return s.deleteUserSessions(username, nil)
}

func (s *BoltTokenStore) DeleteSessionsByVersion(username, version string) error {
	return s.deleteUserSessions(username, &version)
}

func (s *BoltTokenStore) deleteUserSessions(username string, version *string) error {
	if s.db == nil {
		return ErrTokenStoreUnsupported
	}
	if username == "" {
		return nil
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(sessionBucket)
		if b == nil {
			return ErrTokenStoreUnsupported
		}
		var toDelete [][]byte
		if err := b.ForEach(func(k, v []byte) error {
			var rec sessionRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				// Skip malformed records rather than failing the whole sweep;
				// a corrupt record is already unreadable and will be ignored
				// by LookupSession, so leaving it in place is safe.
				return nil
			}
			if rec.Username == username && (version == nil || rec.UserVersion == *version) {
				// Copy k because b.ForEach reuses the slice across iterations.
				toDelete = append(toDelete, append([]byte(nil), k...))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, k := range toDelete {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}
