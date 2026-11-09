package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func TestSeedSourcesUsesGlobalIntervalUnlessOverridden(t *testing.T) {
	st := store.NewMemStore()
	cfg := &config.Config{Sources: []config.SourceConfig{
		{Name: "global", URL: "https://example.com/list", Type: "listparser", Enabled: true},
		{Name: "custom", URL: "https://example.com/custom", Type: "subscription", Enabled: true, RefreshInterval: "1h"},
	}}
	require.NoError(t, seedSources(st, cfg))
	for _, sc := range cfg.Sources {
		src, err := st.GetSource(context.Background(), store.SourceID(sc.Name, sc.URL))
		require.NoError(t, err)
		assert.Equal(t, sc.RefreshInterval, src.RefreshInterval)
		if sc.RefreshInterval == "" {
			assert.Equal(t, 10*time.Minute, src.EffectiveRefreshInterval(10*time.Minute))
		}
		require.NoError(t, st.DeleteSource(context.Background(), src.ID))
	}
	require.NoError(t, seedSources(st, cfg))
	sources, err := st.ListSources(context.Background())
	require.NoError(t, err)
	assert.Empty(t, sources)
}

// TestLeaseStoreEntryOpts_GuardsTypedNil verifies the call-site guard in
// leaseStoreEntryOpts: on a default deployment (no lease_store_path) the entry
// service must be constructed with NO lease-store option at all.
//
// Regression: entry.WithLeaseStore takes the sticky.LeaseStore interface, so a
// nil *sticky.BoltLeaseStore was previously wrapped into a non-nil interface
// that slipped past the option's own nil check. The service then held a
// nil-receiver store whose Restore/Persist return ErrLeaseStoreClosed, logging
// "lease store closed" at boot and shutdown on every default startup.
func TestLeaseStoreEntryOpts_GuardsTypedNil(t *testing.T) {
	t.Run("typed-nil store attaches no option", func(t *testing.T) {
		var typedNil *sticky.BoltLeaseStore // nil pointer, concrete type
		opts := leaseStoreEntryOpts(typedNil)
		require.Empty(t, opts, "a nil lease store must not attach an option")

		// End-to-end through the service: no option means the default in-memory
		// table, whose Restore/Persist are no-ops returning nil. Without the
		// guard these would return sticky.ErrLeaseStoreClosed.
		svc := entry.New(entry.Config{}, nil, opts...)
		require.NoError(t, svc.RestoreLeases(context.Background()))
		require.NoError(t, svc.PersistLeases(context.Background()))
	})

	t.Run("non-nil store attaches the option", func(t *testing.T) {
		ls, err := sticky.OpenBoltLeaseStore(filepath.Join(t.TempDir(), "leases.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = ls.Close() })

		opts := leaseStoreEntryOpts(ls)
		require.Len(t, opts, 1, "a real lease store must attach exactly one option")

		// The persisted-store path still round-trips without error.
		svc := entry.New(entry.Config{}, nil, opts...)
		require.NoError(t, svc.RestoreLeases(context.Background()))
		require.NoError(t, svc.PersistLeases(context.Background()))
	})
}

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
		id        = "admin"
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

// TestUnblacklist_BlacklistedNodeClearsStatus verifies §13 auto-recovery at
// the store layer: Blacklist marks a node StatusBlacklisted, then Unblacklist
// lifts the marker (Status="") so the next probe re-derives the node.
func TestUnblacklist_BlacklistedNodeClearsStatus(t *testing.T) {
	st := store.NewMemStore()
	id := model.ProxyID("1.2.3.4", 8080, model.SchemeHTTP)
	require.NoError(t, st.Save(context.Background(), model.Proxy{
		ID: id, Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP, Enabled: true,
	}))

	bl := storeBlacklister{st: st}
	require.NoError(t, bl.Blacklist(id, "probe failed"))
	p, err := st.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, model.StatusBlacklisted, p.Status, "Blacklist must mark the node blacklisted")
	assert.Equal(t, "probe failed", p.LatestError)

	require.NoError(t, bl.Unblacklist(id))
	p, err = st.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, model.NodeStatus(""), p.Status, "Unblacklist must clear the blacklist marker")
}

// TestUnblacklist_NonBlacklistedIsNoOp verifies the idempotent contract: a
// node that is healthy, unavailable, pending, or disabled is NOT touched by
// Unblacklist (no status change, no error). Disabled in particular must not
// auto-recover via this path.
func TestUnblacklist_NonBlacklistedIsNoOp(t *testing.T) {
	cases := []struct {
		name   string
		status model.NodeStatus
	}{
		{"empty stays empty", ""},
		{"healthy stays healthy", model.StatusHealthy},
		{"unavailable stays unavailable", model.StatusUnavailable},
		{"pending stays pending", model.StatusPending},
		{"disabled stays disabled (no auto-recover)", model.StatusDisabled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := store.NewMemStore()
			id := model.ProxyID("9.9.9.9", 9999, model.SchemeHTTP)
			require.NoError(t, st.Save(context.Background(), model.Proxy{
				ID: id, Host: "9.9.9.9", Port: 9999, Scheme: model.SchemeHTTP,
				Enabled: true, Status: tc.status,
			}))
			bl := storeBlacklister{st: st}
			require.NoError(t, bl.Unblacklist(id), "Unblacklist on non-blacklisted must be no-op")
			p, err := st.Get(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, tc.status, p.Status, "non-blacklisted status must be unchanged")
		})
	}
}

// TestUnblacklist_MissingNodeReturnsError verifies the store layer surfaces
// a Get error (a missing node) rather than silently no-op'ing — the caller
// (entry success path) ignores the error via _ =, but the contract is still
// that a missing node is an error, not a silent success.
func TestUnblacklist_MissingNodeReturnsError(t *testing.T) {
	st := store.NewMemStore()
	bl := storeBlacklister{st: st}
	err := bl.Unblacklist("does-not-exist")
	assert.Error(t, err, "Unblacklist on a missing node must return the Get error")
}
