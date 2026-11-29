package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func cleanupNode(id string, now time.Time) model.Proxy {
	p := model.Proxy{Host: id + ".example", Port: 8080, Scheme: "http", Enabled: true, Source: "subscription", LastCheck: now, ProbeFailureSince: now.Add(-time.Hour), ProbeFailureStreak: 3, Status: model.StatusUnavailable}
	p.ID = model.ProxyIdentity(p)
	return p
}

func TestCleanupProtectsManagedActiveAndInsufficientEvidence(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	st := store.NewMemStore()
	good := cleanupNode("remove", clk.Now())
	nodes := []model.Proxy{good}
	for _, tc := range []struct {
		name   string
		change func(*model.Proxy)
	}{
		{"manual", func(p *model.Proxy) { p.Source = "manual" }},
		{"managed", func(p *model.Proxy) { p.UserManaged = true }},
		{"import", func(p *model.Proxy) { p.SourceID = "imported" }},
		{"disabled", func(p *model.Proxy) { p.Enabled = false }},
		{"alive", func(p *model.Proxy) { p.Alive = true }},
		{"new", func(p *model.Proxy) { p.ProbeFailureSince = time.Time{} }},
		{"recent", func(p *model.Proxy) { p.ProbeFailureSince = clk.Now().Add(-time.Minute) }},
		{"one", func(p *model.Proxy) { p.ProbeFailureStreak = 1 }},
		{"unsupported", func(p *model.Proxy) { p.Scheme = "unknown" }},
		{"blacklisted", func(p *model.Proxy) { p.Status = model.StatusBlacklisted }},
		{"active", func(p *model.Proxy) { p.ActiveConnections = 1 }},
		{"live", func(p *model.Proxy) {}},
		{"lease", func(p *model.Proxy) { p.EgressIP = "203.0.113.1" }},
	} {
		p := cleanupNode(tc.name, clk.Now())
		tc.change(&p)
		nodes = append(nodes, p)
	}
	require.NoError(t, st.BulkSave(ctx, nodes))
	require.NoError(t, st.SaveSource(ctx, store.Source{ID: "imported", Type: "manual"}))
	s := New(nil, nil, st, Config{Cleanup: config.DefaultCleanup()}, WithClock(clk), WithActiveLookup(func(id string) int {
		if id == cleanupNode("live", clk.Now()).ID {
			return 1
		}
		return 0
	}), WithLeaseLookup(func(ip string) int64 {
		if ip != "" {
			return 1
		}
		return 0
	}))
	status, err := s.cleanupUnavailable(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, status.Removed)
	remaining, err := st.List(ctx, store.Filter{})
	require.NoError(t, err)
	require.Len(t, remaining, len(nodes)-1)
	fresh := good
	fresh.Alive = false
	fresh.LastCheck = time.Time{}
	fresh.ProbeFailureSince = time.Time{}
	fresh.ProbeFailureStreak = 0
	require.NoError(t, s.saveFetched(ctx, []model.Proxy{fresh}))
	_, err = st.Get(ctx, good.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	clk.mu.Lock()
	clk.now = clk.now.Add(25 * time.Hour)
	clk.mu.Unlock()
	require.NoError(t, s.saveFetched(ctx, []model.Proxy{fresh}))
	_, err = st.Get(ctx, good.ID)
	require.NoError(t, err)
}

func TestCleanupWaitsForRemoteFailureAndPreservesOtherRegion(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	st := store.NewMemStore()
	p := cleanupNode("regional", clk.Now())
	require.NoError(t, st.Save(ctx, p))
	svc := probe.New(st)
	svc.Now = clk.Now
	a, token, err := svc.Create(ctx, probe.Agent{Name: "Overseas", Enabled: true})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.2", "127.0.0.1"))
	s := New(nil, nil, st, Config{Cleanup: config.DefaultCleanup()}, WithClock(clk))
	status, err := s.cleanupUnavailable(ctx)
	require.NoError(t, err)
	require.Zero(t, status.Removed)
	for _, alive := range []bool{true, false} {
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Len(t, job.Work, 1)
		require.NoError(t, svc.Report(ctx, a.ID, token, probe.Report{RunID: job.RunID, LeaseID: job.LeaseID, SourceIP: job.SourceIP, Results: []probe.Measurement{{NodeID: p.ID, ConfigHash: job.Work[0].Ref.Hash, Alive: alive}}}))
		status, err = s.cleanupUnavailable(ctx)
		require.NoError(t, err)
		if alive {
			require.Zero(t, status.Removed)
			require.Equal(t, 1, status.Protected)
		} else {
			require.Equal(t, 1, status.Removed)
		}
	}
}

func TestProbeFailureWindowResetsAfterSuccess(t *testing.T) {
	now := time.Now()
	p := cleanupNode("window", now)
	checked := p
	checked.Alive = true
	checked.LastCheck = now.Add(time.Minute)
	p = mergeCheckResult(p, checked)
	require.Zero(t, p.ProbeFailureStreak)
	require.True(t, p.ProbeFailureSince.IsZero())
	checked = p
	checked.Alive = false
	checked.LastCheck = now.Add(2 * time.Minute)
	p = mergeCheckResult(p, checked)
	require.Equal(t, 1, p.ProbeFailureStreak)
	require.Equal(t, checked.LastCheck, p.ProbeFailureSince)
}

func TestCleanupOfflineGraceIsExplicit(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	st := store.NewMemStore()
	svc := probe.New(st)
	svc.Now = clk.Now
	_, _, err := svc.Create(ctx, probe.Agent{Name: "offline"})
	require.NoError(t, err)
	clk.mu.Lock()
	clk.now = clk.now.Add(2 * time.Hour)
	clk.mu.Unlock()
	require.NoError(t, st.Save(ctx, cleanupNode("expired-grace", clk.Now())))
	policy := config.DefaultCleanup()
	s := New(nil, nil, st, Config{Cleanup: policy}, WithClock(clk))
	status, err := s.cleanupUnavailable(ctx)
	require.NoError(t, err)
	require.Zero(t, status.Removed)
	policy.OfflineGraceS = 3600
	s = New(nil, nil, st, Config{Cleanup: policy}, WithClock(clk))
	status, err = s.cleanupUnavailable(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, status.Removed)
}
