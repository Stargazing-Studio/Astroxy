package probe

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestOfflineCleanupGracePreservesEvidenceAndRejoins(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		now := time.Now().UTC()
		s := New(st)
		s.Now = func() time.Time { return now }
		seed(t, st, 1)
		p, err := st.Get(ctx, "node-00")
		require.NoError(t, err)
		a, token, err := s.Create(ctx, Agent{Name: "offline", IntervalS: 86400})
		require.NoError(t, err)
		check := func(want bool) {
			t.Helper()
			protected, err := s.CleanupProtection(ctx, []model.Proxy{p})
			require.NoError(t, err)
			require.Equal(t, want, protected[p.ID])
		}
		now = now.Add(7 * 24 * time.Hour)
		check(true)
		s.OfflineCleanupGrace = time.Hour
		check(false)
		list, err := s.List(ctx)
		require.NoError(t, err)
		require.Equal(t, "grace_expired", list[0].CleanupProtection)
		_, matrix, err := s.Matrix(ctx)
		require.NoError(t, err)
		require.Empty(t, matrix[0].Results)
		a.Enabled = false
		require.NoError(t, s.Update(ctx, a.ID, a))
		a.Enabled = true
		require.NoError(t, s.Update(ctx, a.ID, a))
		check(true)
		require.NoError(t, s.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		_, err = s.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := s.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.NoError(t, s.Report(ctx, a.ID, token, response(job, true)))
		now = now.Add(time.Hour)
		check(true)
		now = now.Add(48 * time.Hour)
		check(false)
		require.NoError(t, s.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		check(true)
	})
}

func TestCleanupGraceBoundaryAndLegacyRecords(t *testing.T) {
	now := time.Now()
	s := &Service{Now: func() time.Time { return now }, OfflineCleanupGrace: time.Hour}
	for _, tc := range []struct {
		name   string
		agent  Agent
		reason string
	}{
		{"legacy", Agent{Enabled: true}, "awaiting_heartbeat"},
		{"new", Agent{Enabled: true, EnabledSince: now.Add(-time.Minute)}, "grace"},
		{"boundary", Agent{Enabled: true, LastSeen: now.Add(-time.Hour)}, "grace_expired"},
		{"within", Agent{Enabled: true, LastSeen: now.Add(-time.Hour + time.Nanosecond)}, "grace"},
		{"online", Agent{Enabled: true, LastSeen: now.Add(-time.Second)}, "online"},
		{"disabled", Agent{}, "disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) { reason, _ := s.cleanupParticipation(tc.agent); require.Equal(t, tc.reason, reason) })
	}
}
