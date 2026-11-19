package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type checkResultScheduler struct {
	fakeScheduler
	result scheduler.CheckStatus
}

func (s *checkResultScheduler) CheckJob(id string) (scheduler.CheckStatus, bool) {
	return s.result, id == s.result.JobID
}

func (s *checkResultScheduler) LatestCheck() (scheduler.CheckStatus, bool) {
	return s.result, s.result.JobID != ""
}

func TestCheckStatusRecoversTerminalResultAndReportsMissingJob(t *testing.T) {
	s, _, _, a := newServer(t)
	s.sched = &checkResultScheduler{result: scheduler.CheckStatus{JobID: "job", Total: 10, Done: 3, Healthy: 2, Unhealthy: 1, Err: "disk full"}}
	token, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "GET", "/api/check/active?job_id=job", token)
	require.Equal(t, http.StatusOK, w.Code)
	var result scheduler.CheckStatus
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "disk full", result.Err)
	assert.False(t, result.Running)
	assert.Equal(t, 3, result.Done)
	w = do(s, "GET", "/api/check/active?job_id=missing", token)
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = do(s, "GET", "/api/check/active", token)
	assert.JSONEq(t, `{}`, w.Body.String())
	w = do(s, "GET", "/api/check/active?latest=true", token)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "job", result.JobID)
	assert.Equal(t, 3, result.Done)
	assert.False(t, result.Running)
}

func TestSourcePatchRejectsInvalidValuesWithoutChangingRecord(t *testing.T) {
	s, st, _, a := newServer(t)
	token, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "POST", "/api/sources", token, []byte(`{"name":"test","url":"https://example.com/list","format":"raw","scheme":"socks5","timeout_s":42}`))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created sourceDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	for _, body := range []string{`{"timeout_s":1.5}`, `{"timeout_s":1e30}`, `{"timeout_s":"30"}`, `{"enabled":"false"}`, `{"scheme":null}`, `{"format":"typo"}`, `{"url":false}`} {
		t.Run(body, func(t *testing.T) {
			w := do(s, "PUT", "/api/sources/"+created.ID, token, []byte(body))
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			stored, err := st.GetSource(context.Background(), created.ID)
			require.NoError(t, err)
			assert.Equal(t, 42, stored.TimeoutS)
			assert.Equal(t, "socks5", stored.Scheme)
			assert.Equal(t, "raw", stored.Format)
			assert.True(t, stored.Enabled)
		})
	}
}

func TestSourceRenameKeepsNodesUnderTheNewFilter(t *testing.T) {
	s, st, _, a := newServer(t)
	src := store.Source{ID: store.SourceID("old", "https://example.com/list"), Name: "old", URL: "https://example.com/list", Type: "subscription", Format: "raw", Enabled: true}
	require.NoError(t, st.SaveSource(context.Background(), src))
	p := model.Proxy{ID: "node", SourceID: src.ID, Source: src.Name, Host: "example.com", Port: 80, Scheme: model.SchemeHTTP, Enabled: false, Name: "manual name"}
	require.NoError(t, st.Save(context.Background(), p))
	token, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "PUT", "/api/sources/"+src.ID, token, []byte(`{"name":"new"}`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var renamed sourceDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &renamed))
	w = do(s, "GET", "/api/nodes?sourceId="+renamed.ID, token)
	var result struct {
		Items []nodeDTO `json:"items"`
		Total int       `json:"total"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, 1, result.Total)
	assert.Equal(t, "new", result.Items[0].Source)
	assert.Equal(t, renamed.ID, result.Items[0].SourceID)
	assert.Equal(t, "manual name", result.Items[0].Name)
	assert.False(t, result.Items[0].Enabled)
}

func TestUnknownNodeProtocolIsRejectedForCreatePatchAndFilter(t *testing.T) {
	s, st, _, a := newServer(t)
	token, _ := issueTestSession(t, s, a, "review", "admin")
	p := model.Proxy{ID: "keep", Scheme: model.SchemeHTTP, Host: "example.com", Port: 80, Enabled: true}
	require.NoError(t, st.Save(context.Background(), p))
	for _, req := range [][3]string{
		{"POST", "/api/nodes", `{"name":"new","host":"example.com","port":80,"protocol":"sock5"}`},
		{"PUT", "/api/nodes/keep", `{"protocol":"sock5"}`},
		{"GET", "/api/nodes?protocol=sock5", ""},
		{"GET", "/api/nodes/export?protocol=sock5", ""},
	} {
		w := do(s, req[0], req[1], token, []byte(req[2]))
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	}
	current, err := st.Get(context.Background(), "keep")
	require.NoError(t, err)
	assert.Equal(t, model.SchemeHTTP, current.Scheme)
}

func TestDiagnosticStatsUseWholePoolAndLiveTraffic(t *testing.T) {
	s, st, _, a := newServer(t)
	ps := make([]model.Proxy, 105)
	for i := range ps {
		ps[i] = model.Proxy{ID: fmt.Sprintf("node-%03d", i), Host: "example.com", Port: 80, Scheme: model.SchemeHTTP, SuccessCount: 1, Enabled: true}
	}
	ps[104].SuccessCount = 500
	ps[0].DownloadTotal = 1024
	ps[104].LatencyMs, ps[104].LastCheck = 100, time.Now()
	require.NoError(t, st.BulkSave(context.Background(), ps))
	s.metrics.RecordTraffic(ps[104].ID, 10, 2048)
	s.metrics.IncActive(ps[104].ID)
	s.metrics.RecordSuccess(ps[104].ID)
	s.metrics.RecordFailure(ps[0].ID)
	token, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "GET", "/api/stats", token)
	require.Equal(t, http.StatusOK, w.Code)
	var stats statsDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stats))
	assert.Equal(t, 604, stats.ProbeSuccessCount)
	assert.EqualValues(t, 1, stats.ForwardSuccessCount)
	assert.EqualValues(t, 1, stats.ForwardFailureCount)
	w = do(s, "GET", "/api/diagnostics/top-traffic?limit=1", token)
	var top []nodeDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &top))
	require.Len(t, top, 1)
	assert.Equal(t, ps[104].ID, top[0].ID)
	assert.EqualValues(t, 2048, top[0].DownloadTotal)
	assert.Equal(t, 1, top[0].ActiveConns)
	w = do(s, "GET", "/api/diagnostics/latency-distribution", token)
	var distribution []struct {
		Count int `json:"count"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &distribution))
	total := 0
	for _, band := range distribution {
		total += band.Count
	}
	assert.Equal(t, 1, total)
}

func TestProblematicNodesRequireRecordedProbeFailures(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()
	require.NoError(t, st.BulkSave(ctx, []model.Proxy{
		{ID: "pending", Enabled: true},
		{ID: "healthy", Enabled: true, SuccessCount: 50},
	}))
	token, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "GET", "/api/diagnostics/problematic", token)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `[]`, w.Body.String())
	require.NoError(t, st.BulkSave(ctx, []model.Proxy{
		{ID: "intermittent", Enabled: true, SuccessCount: 20, FailureCount: 1},
		{ID: "failed", Enabled: true, FailureCount: 2},
	}))
	w = do(s, "GET", "/api/diagnostics/problematic?limit=1", token)
	var nodes []nodeDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &nodes))
	require.Len(t, nodes, 1)
	assert.Equal(t, "failed", nodes[0].ID)
	w = do(s, "GET", "/api/diagnostics/problematic", token)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &nodes))
	require.Len(t, nodes, 2)
	assert.Equal(t, "intermittent", nodes[1].ID)
}

func TestPlainNodeExportIncludesInactiveNodesWithoutSubscriptionToken(t *testing.T) {
	s, st, _, a := newServer(t)
	ps := []model.Proxy{
		{ID: "pending", Host: "example.com", Port: 80, Scheme: model.SchemeHTTP, Enabled: true},
		{ID: "disabled", Host: "example.org", Port: 1080, Scheme: model.SchemeSocks5, Status: model.StatusDisabled},
	}
	require.NoError(t, st.BulkSave(context.Background(), ps))
	s.SetSubToken("")
	token, _ := issueTestSession(t, s, a, "review", "viewer")
	w := do(s, "GET", "/api/nodes/export?format=plain", token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "http://example.com:80")
	assert.Contains(t, w.Body.String(), "socks5://example.org:1080")
	assert.Contains(t, w.Header().Get("Content-Type"), "text/plain")
	w = do(s, "GET", "/api/nodes/export?format=plain&protocol=SOCKS5", token)
	assert.NotContains(t, w.Body.String(), "example.com")
	assert.Contains(t, w.Body.String(), "example.org")
	w = do(s, "GET", "/api/nodes/export?format=plain", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

type rejectedProbeStore struct{ store.Store }

func (s rejectedProbeStore) Save(context.Context, model.Proxy) error { return errors.New("disk full") }

func TestDistributeRefreshReportsPersistenceFailure(t *testing.T) {
	s, st, _, a := newServer(t)
	p := model.Proxy{ID: "node", Scheme: model.SchemeHTTP, Host: "example.com", Port: 80, Enabled: true}
	require.NoError(t, st.Save(context.Background(), p))
	s.store = rejectedProbeStore{st}
	s.checker = checker.New(1, 1, "http://probe.test", 0, checker.WithDialer(&stubDialer{}), checker.WithDoer(&stubDoer{latencyMs: 42}))
	token, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "POST", "/api/distribute/refresh", token, []byte(`{"ids":["node","node"]}`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var result refreshResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Zero(t, result.Refreshed)
	require.Len(t, result.Errors, 1)
	assert.Equal(t, "node", result.Errors[0]["id"])
	assert.Equal(t, "disk full", result.Errors[0]["error"])
	current, err := st.Get(context.Background(), "node")
	require.NoError(t, err)
	assert.True(t, current.LastCheck.IsZero())
}

func TestTrafficWindowIsBounded(t *testing.T) {
	s, _, _, a := newServer(t)
	token, _ := issueTestSession(t, s, a, "review", "viewer")
	w := do(s, "GET", "/api/traffic?hours=1000000000", token)
	require.Equal(t, http.StatusOK, w.Code)
	var buckets []trafficBucketDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &buckets))
	assert.Len(t, buckets, 168)
}
