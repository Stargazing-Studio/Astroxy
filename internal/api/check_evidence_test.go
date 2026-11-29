package api

import (
	"context"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestCoverageSeparatesUnsupportedBlockedAndUnmeasuredNodes(t *testing.T) {
	s, st, _, _ := newServer(t)
	token := loginOK(t, s)
	now := time.Now()
	base := model.Proxy{Host: "p.example", Port: 80, Scheme: "http", Enabled: true, LastCheck: now}
	var nodes []model.Proxy
	for _, id := range []string{"healthy", "failed", "pending", "expired", "unsupported", "blocked", "disabled", "blacklisted"} {
		p := base
		p.ID = id
		switch id {
		case "healthy":
			p.Alive = true
			p.HealthExpiresAt = now.Add(time.Hour)
		case "failed":
			p.Observation = &model.ProbeObservation{CheckedAt: now, Steps: []model.ProbeStep{{Stage: "target", State: "failed", Error: "context deadline exceeded"}}}
		case "pending":
			p.LastCheck = time.Time{}
		case "expired":
			p.Alive = true
			p.HealthExpiresAt = now.Add(-time.Second)
		case "unsupported":
			p.Scheme = "vmess"
			p.Transport = &model.Transport{Network: "ws"}
			p.LatestError = "legacy unsupported transport failure"
		case "blocked":
			p.LatestError = "outbound address is not permitted: 198.18.0.8"
		case "disabled":
			p.Enabled = false
		case "blacklisted":
			p.Status = model.StatusBlacklisted
		}
		nodes = append(nodes, p)
	}
	require.NoError(t, st.BulkSave(context.Background(), nodes))
	require.Equal(t, 401, do(s, "GET", "/api/diagnostics/check-coverage", "", nil).Code)
	w := do(s, "GET", "/api/diagnostics/check-coverage", token, nil)
	require.Equal(t, 200, w.Code)
	var coverage checkCoverage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &coverage))
	require.Equal(t, checkCoverage{Total: 8, Healthy: 1, Failed: 1, Pending: 1, Expired: 1, Unsupported: 1, Blocked: 1, Disabled: 1, Blacklisted: 1}, coverage)
	w = do(s, "GET", "/api/diagnostics/error-distribution", token, nil)
	var dist []struct {
		Type  string
		Count int
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dist))
	require.Equal(t, 1, dist[0].Count)
	require.Equal(t, "Connection Timeout", dist[0].Type)
	w = do(s, "GET", "/api/nodes/failed", token, nil)
	require.Contains(t, w.Body.String(), "context deadline exceeded")
	for _, tc := range []struct{ value, want string }{{"context deadline exceeded", "Connection Timeout"}, {"operation timed out", "Connection Timeout"}, {"lookup example: getaddrinfow failed", "DNS Resolution"}, {"x509: invalid certificate", "SSL Error"}} {
		require.Equal(t, tc.want, categorizeError(tc.value))
	}
}

func TestManualUnsupportedCheckDoesNotInventLastCheck(t *testing.T) {
	s, st, _, _ := newServer(t)
	s.checker = checker.New(1, 1, "https://target.example", 1)
	token := loginOK(t, s)
	p := model.Proxy{ID: "unsupported", Host: "p.example", Port: 80, Scheme: "vmess", Enabled: true, Transport: &model.Transport{Network: "ws"}}
	require.NoError(t, st.Save(context.Background(), p))
	w := do(s, "POST", "/api/nodes/unsupported/probe", token, nil)
	require.Equal(t, 409, w.Code, w.Body.String())
	got, err := st.Get(context.Background(), p.ID)
	require.NoError(t, err)
	require.True(t, got.LastCheck.IsZero())
	require.Zero(t, got.FailureCount)
	require.Equal(t, "unsupported_transport", got.Observation.Skipped)
	affected, failures := s.bulkProbe(context.Background(), []string{p.ID})
	require.Zero(t, affected)
	require.Len(t, failures, 1)
	got, err = st.Get(context.Background(), p.ID)
	require.NoError(t, err)
	require.True(t, got.LastCheck.IsZero())
	require.Zero(t, got.FailureCount)
}

func TestManualSkippedProbeWritesAttemptButNotFailure(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()
	at := time.Now()
	p := model.Proxy{ID: "blocked", Host: "p.example", Port: 80, Scheme: "http", Enabled: true, Alive: true, LastCheck: at.Add(-time.Minute), SuccessCount: 3}
	require.NoError(t, st.Save(ctx, p))
	checked := p
	checked.CheckSkipped = "policy_blocked"
	checked.Observation = &model.ProbeObservation{CheckedAt: at, Skipped: checked.CheckSkipped}
	_, err := s.persistProbe(ctx, checked)
	require.ErrorIs(t, err, errCheckSkipped)
	require.Equal(t, 409, statusForErr(err))
	got, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, 3, got.SuccessCount)
	require.Zero(t, got.FailureCount)
	require.Equal(t, p.LastCheck, got.LastCheck)
	require.Equal(t, model.StatusPending, got.CurrentStatus())
	_, err = s.persistProbe(ctx, p)
	require.ErrorIs(t, err, errStaleProbe)
	unchanged, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, got, unchanged)
}
