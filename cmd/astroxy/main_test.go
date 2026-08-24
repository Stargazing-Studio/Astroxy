package main

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// TestSeedUsers covers the bootstrap-admin seeding path in seedUsers:
//
//   - a plaintext cfg.Auth.Password is bcrypt-hashed before being stored,
//   - a "$2"-prefixed cfg.Auth.Password is treated as a pre-hashed bcrypt
//     digest and stored VERBATIM (not double-hashed), so RBAC
//     store.VerifyPassword login still matches the plaintext the operator
//     types — mirroring internal/auth.equalPassword's $2 detection on the
//     legacy password-only login path,
//   - and a second seedUsers call on a now-non-empty store is a no-op
//     (idempotence: the seeded record is neither duplicated nor overwritten).
func TestSeedUsers(t *testing.T) {
	const (
		id       = "admin"
		plaintext = "s3cret-pw"
	)

	t.Run("plaintext password is hashed", func(t *testing.T) {
		st := store.NewMemStore()
		cfg := &config.Config{}
		cfg.ApplyDefaults()
		cfg.Auth.Password = plaintext

		if err := seedUsers(st, cfg, nil); err != nil {
			t.Fatalf("seedUsers: %v", err)
		}
		u, err := st.GetUser(context.Background(), id)
		if err != nil {
			t.Fatalf("GetUser: %v", err)
		}
		// Must NOT be the plaintext — hashing has to happen.
		assert.NotEqual(t, plaintext, u.PasswordHash)
		// And the plaintext must verify against the stored hash.
		assert.True(t, store.VerifyPassword(u.PasswordHash, plaintext),
			"plaintext must verify against stored hash")
	})

	t.Run("prefixed bcrypt digest is stored verbatim", func(t *testing.T) {
		// Precompute a real bcrypt digest of the plaintext, as an operator
		// pasting a digest into configs/config.yaml would.
		digest, err := store.HashPassword(plaintext)
		if err != nil {
			t.Fatalf("precompute digest: %v", err)
		}
		assert.True(t, strings.HasPrefix(digest, "$2"), "bcrypt digest must be $2-prefixed")

		st := store.NewMemStore()
		cfg := &config.Config{}
		cfg.ApplyDefaults()
		cfg.Auth.Password = digest // a "$2"-prefixed digest, not plaintext

		if err := seedUsers(st, cfg, nil); err != nil {
			t.Fatalf("seedUsers: %v", err)
		}
		u, err := st.GetUser(context.Background(), id)
		if err != nil {
			t.Fatalf("GetUser: %v", err)
		}
		// Stored VERBATIM — NOT double-hashed.
		assert.Equal(t, digest, u.PasswordHash,
			"$2-prefixed digest must be stored verbatim, not re-hashed")
		// And the plaintext must still verify against the pass-through digest.
		assert.True(t, store.VerifyPassword(u.PasswordHash, plaintext),
			"plaintext must verify against the verbatim digest")
	})

	t.Run("idempotent on non-empty store", func(t *testing.T) {
		st := store.NewMemStore()
		cfg := &config.Config{}
		cfg.ApplyDefaults()
		cfg.Auth.Password = plaintext

		if err := seedUsers(st, cfg, nil); err != nil {
			t.Fatalf("first seedUsers: %v", err)
		}
		before, err := st.GetUser(context.Background(), id)
		if err != nil {
			t.Fatalf("GetUser before: %v", err)
		}

		// Second call on the now-non-empty store must be a no-op.
		if err := seedUsers(st, cfg, nil); err != nil {
			t.Fatalf("second seedUsers: %v", err)
		}
		users, err := st.ListUsers(context.Background())
		if err != nil {
			t.Fatalf("ListUsers: %v", err)
		}
		assert.Len(t, users, 1, "second seedUsers must not add a user")

		after, err := st.GetUser(context.Background(), id)
		if err != nil {
			t.Fatalf("GetUser after: %v", err)
		}
		assert.Equal(t, before.PasswordHash, after.PasswordHash,
			"PasswordHash must be unchanged by the second (no-op) seedUsers call")
	})
}
