package scheduler

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestFetchPreservesAndRecoversFailureSummary(t *testing.T) {
	for _, summary := range []string{"context deadline exceeded", ""} {
		st := store.NewMemStore()
		now := time.Now()
		p := model.Proxy{Host: "failed.example", Port: 80, Scheme: "http", Enabled: true, LastCheck: now, LatestError: summary, FailureCount: 3, Observation: &model.ProbeObservation{CheckedAt: now, Steps: []model.ProbeStep{{Stage: "target", State: "failed", Error: "context deadline exceeded"}}}}
		p.ID = model.ProxyIdentity(p)
		require.NoError(t, st.Save(context.Background(), p))
		s := New(nil, nil, st, Config{})
		fresh := model.Proxy{ID: p.ID, Host: p.Host, Port: p.Port, Scheme: p.Scheme, Enabled: true}
		require.NoError(t, s.saveFetched(context.Background(), []model.Proxy{fresh}))
		got, err := st.Get(context.Background(), p.ID)
		require.NoError(t, err)
		require.Equal(t, "context deadline exceeded", got.LatestError)
		require.Equal(t, p.LastCheck, got.LastCheck)
		require.Equal(t, 3, got.FailureCount)
	}
}

func TestSkippedMeasurementPersistsReasonProtectsCleanupAndCanRecover(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	st := store.NewMemStore()
	p := cleanupNode("blocked", clk.Now())
	p.FailureCount = 3
	p.ExpiresAt = clk.Now().Add(-time.Minute)
	require.NoError(t, st.Save(ctx, p))
	s := New(nil, nil, st, Config{CheckInterval: time.Minute, Cleanup: config.DefaultCleanup()}, WithClock(clk))
	checked := p
	checked.CheckSkipped = "policy_blocked"
	checked.Observation = &model.ProbeObservation{CheckedAt: clk.Now().Add(time.Second), Skipped: checked.CheckSkipped, Steps: []model.ProbeStep{{Stage: "tcp", State: "skipped", Error: "outbound address is not permitted: 198.18.0.8"}}}
	s.finishCheck(&checked)
	counts, err := s.persistCheckOutcomes(ctx, []model.Proxy{checked})
	require.NoError(t, err)
	require.Equal(t, 1, counts.skipped)
	got, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, p.FailureCount, got.FailureCount)
	require.Equal(t, p.LastCheck, got.LastCheck)
	require.Equal(t, "policy_blocked", got.CheckBlockReason())
	status, err := s.cleanupUnavailable(ctx)
	require.NoError(t, err)
	require.Zero(t, status.Removed)
	removed, err := s.reapExpired(ctx)
	require.NoError(t, err)
	require.Zero(t, removed)
	stale := p
	stale.Alive = true
	counts, err = s.persistCheckOutcomes(ctx, []model.Proxy{stale})
	require.NoError(t, err)
	require.Equal(t, 1, counts.skipped)
	recovered := got
	recovered.Alive = true
	recovered.LatestError = ""
	recovered.LastCheck = checked.Observation.CheckedAt.Add(time.Second)
	recovered.Observation = &model.ProbeObservation{CheckedAt: recovered.LastCheck}
	counts, err = s.persistCheckOutcomes(ctx, []model.Proxy{recovered})
	require.NoError(t, err)
	require.Equal(t, 1, counts.healthy)
	got, err = st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Empty(t, got.CheckBlockReason())
	require.Zero(t, got.ProbeFailureStreak)
}
