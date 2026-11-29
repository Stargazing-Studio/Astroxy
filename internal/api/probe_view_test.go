package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/stretchr/testify/require"
)

func TestProbeViewSubscriptionsAndDistribution(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()
	now := time.Now()
	s.clock = func() time.Time { return now }
	p := model.Proxy{ID: "remote-only", Host: "remote.example", Port: 8080, Scheme: "http", Enabled: true, Source: "subscription", LatencyMs: 999, EgressIP: "203.0.113.1", IPQualityScore: 90}
	local := model.Proxy{ID: "local-only", Host: "local.example", Port: 8080, Scheme: "http", Enabled: true, Alive: true, LastCheck: now, HealthExpiresAt: now.Add(time.Hour)}
	require.NoError(t, st.BulkSave(ctx, []model.Proxy{p, local}))
	svc := s.probes()
	a, token, err := svc.Create(ctx, probe.Agent{Name: "Shanghai"})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.5", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	report := probe.Report{RunID: job.RunID, LeaseID: job.LeaseID, SourceIP: job.SourceIP}
	for _, work := range job.Work {
		report.Results = append(report.Results, probe.Measurement{NodeID: work.Ref.ID, ConfigHash: work.Ref.Hash, Alive: work.Ref.ID == p.ID, LatencyMs: 30, EgressIP: "203.0.113.6"})
	}
	require.NoError(t, svc.Report(ctx, a.ID, token, report))
	admin := loginOK(t, s)
	w := do(s, "GET", "/api/distribute?probe_view="+a.ID+"&count=10", admin)
	require.Equal(t, 200, w.Code, w.Body.String())
	var result distributeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, 1, result.Total)
	require.Equal(t, a.ID, result.HealthView)
	require.Equal(t, 30, result.Nodes[0].Latency)
	require.Equal(t, "203.0.113.6", result.Nodes[0].EgressIP)
	require.Zero(t, result.Nodes[0].IPQualityScore)
	path := "/api/sub?token=" + testSubToken + "&format=plain&probe_view=" + a.ID
	w = do(s, "GET", path, "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "remote.example")
	require.NotContains(t, w.Body.String(), "local.example")
	require.Equal(t, "1", w.Header().Get("X-Astroxy-Node-Count"))
	rec, err := s.selections().Save(ctx, selection.Record{Name: "Remote", Kind: "group", Spec: model.SelectionSpec{Version: 1, ProbeView: a.ID, MaxLatency: 50}}, "admin", true)
	require.NoError(t, err)
	for _, endpoint := range []string{"/api/nodes?selection_id=", "/api/distribute?count=10&selection_id=", "/api/sub?token=" + testSubToken + "&format=plain&selection_id="} {
		w = do(s, "GET", endpoint+rec.ID, admin)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "remote.example")
		require.NotContains(t, w.Body.String(), "local.example")
	}
	saved, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.False(t, saved.Alive)
	require.Equal(t, 999, saved.LatencyMs)
	require.Equal(t, 400, do(s, "GET", path+"&alive=false", "").Code)
	now = now.Add(20 * time.Minute)
	w = do(s, "GET", path, "")
	require.Equal(t, 200, w.Code)
	require.Empty(t, strings.TrimSpace(w.Body.String()))
	w = do(s, "GET", "/api/sub?token="+testSubToken+"&format=plain", "")
	require.Contains(t, w.Body.String(), "local.example")
	a.Enabled = false
	require.NoError(t, svc.Update(ctx, a.ID, a))
	require.Equal(t, 400, do(s, "GET", path, "").Code)
	require.Equal(t, 404, do(s, "GET", "/api/distribute?probe_view=missing", admin).Code)
}
