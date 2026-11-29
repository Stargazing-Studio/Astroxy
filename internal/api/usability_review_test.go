package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func TestNodeConnectionEditInvalidatesHealth(t *testing.T) {
	s, st, _, a := newServer(t)
	p := model.Proxy{Host: "192.0.2.1", Port: 8080, Scheme: model.SchemeHTTP,
		Enabled: true, Alive: true, Status: model.StatusHealthy, LastCheck: time.Now(),
		HealthExpiresAt: time.Now().Add(time.Hour), NextCheckAt: time.Now().Add(time.Hour),
		LatencyMs: 15, SpeedKBps: 200, EgressIP: "203.0.113.1", IPQualityScore: 95,
		ProbeFailureStreak: 3, LatestError: "previous error"}
	p.ID = model.ProxyIdentity(p)
	require.NoError(t, st.Save(context.Background(), p))
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "PUT", "/api/nodes/"+p.ID, tok, []byte(`{"password":"new-secret"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	p.Password = "new-secret"
	got, err := st.Get(context.Background(), model.ProxyIdentity(p))
	require.NoError(t, err)
	assert.False(t, got.Alive)
	assert.Equal(t, model.StatusPending, got.CurrentStatus())
	assert.True(t, got.LastCheck.IsZero())
	assert.True(t, got.HealthExpiresAt.IsZero())
	assert.True(t, got.NextCheckAt.IsZero())
	assert.Zero(t, got.ProbeFailureStreak)
	assert.Zero(t, got.LatencyMs)
	assert.Zero(t, got.SpeedKBps)
	assert.Empty(t, got.EgressIP)
	assert.Zero(t, got.IPQualityScore)
	assert.Empty(t, got.LatestError)
}

func TestNodeEditCannotOverwriteExistingIdentity(t *testing.T) {
	s, st, _, a := newServer(t)
	p := model.Proxy{Host: "192.0.2.1", Port: 8080, Scheme: model.SchemeHTTP, Enabled: true, Name: "first"}
	p.ID = model.ProxyIdentity(p)
	other := p
	other.Port, other.Name = 8081, "keep this node"
	other.ID = model.ProxyIdentity(other)
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{p, other}))
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "PUT", "/api/nodes/"+p.ID, tok, []byte(`{"port":8081}`))
	require.Equal(t, 409, w.Code, w.Body.String())
	got, err := st.Get(context.Background(), other.ID)
	require.NoError(t, err)
	assert.Equal(t, other.Name, got.Name)
	_, err = st.Get(context.Background(), p.ID)
	require.NoError(t, err)
}

func TestDuplicateNodeCreatePreservesExistingState(t *testing.T) {
	s, st, _, a := newServer(t)
	p := model.Proxy{Host: "192.0.2.1", Port: 8080, Scheme: model.SchemeHTTP, Name: "keep", Status: model.StatusBlacklisted}
	p.ID = model.ProxyIdentity(p)
	require.NoError(t, st.Save(context.Background(), p))
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "POST", "/api/nodes", tok, []byte(`{"host":"192.0.2.1","port":8080,"protocol":"HTTP"}`))
	require.Equal(t, 409, w.Code, w.Body.String())
	got, err := st.Get(context.Background(), p.ID)
	require.NoError(t, err)
	assert.Equal(t, p, got)
}

func TestSubscriptionFiltersClientSupportBeforeLimit(t *testing.T) {
	for _, format := range []string{"clash", "surge", "quantumult", "loon"} {
		t.Run(format, func(t *testing.T) {
			s, st, _, a := newServer(t)
			unsupported := model.SchemeVLESS
			if format == "clash" {
				unsupported = model.SchemeSocks4
			}
			ps := []model.Proxy{
				{ID: "unsupported", Host: "192.0.2.1", Port: 443, Scheme: unsupported, Enabled: true, Alive: true, LastCheck: time.Now(), LatencyMs: 1, UploadTotal: 111},
				{ID: "supported", Host: "192.0.2.2", Port: 8080, Scheme: model.SchemeHTTP, Name: "usable-node", Enabled: true, Alive: true, LastCheck: time.Now(), LatencyMs: 100, UploadTotal: 222},
			}
			require.NoError(t, st.BulkSave(context.Background(), ps))
			w := do(s, "GET", "/api/sub?format="+format+"&limit=1&token="+testSubToken, "")
			require.Equal(t, 200, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "192.0.2.2")
			assert.Empty(t, w.Header().Get("subscription-userinfo"), "node totals are not a client allowance")
			tok, _ := issueTestSession(t, s, a, "review", "admin")
			w = do(s, "GET", "/api/distribute?format="+format+"&count=1&strategy=least-latency", tok)
			require.Equal(t, 200, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "192.0.2.2")
		})
	}
}

func TestPartialSettingsSavePreservesOtherFields(t *testing.T) {
	s, _, _, a := newServer(t, func(cfg *config.Config) {
		cfg.AutoRefresh = true
		cfg.Entry.AllowLan = true
		cfg.EnableGeoIP = true
		cfg.Strategy = "weighted"
	})
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "PUT", "/api/config", tok, []byte(`{"systemName":"changed"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Equal(t, "changed", s.cfg.SystemName)
	assert.True(t, s.cfg.AutoRefresh)
	assert.True(t, s.cfg.Entry.AllowLan)
	assert.True(t, s.cfg.EnableGeoIP)
	assert.True(t, s.cfg.EnableMetrics)
	assert.Equal(t, "weighted", s.cfg.Strategy)
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, false, out["requiresReload"])
}

func TestRestartRequirementSurvivesSaveReloadAndPageLoad(t *testing.T) {
	s, _, _, a := newServer(t)
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	for _, req := range []struct{ method, path, body string }{
		{"PUT", "/api/config", `{"httpPort":18080,"mode":"distributor"}`},
		{"PUT", "/api/config", `{"systemName":"another save"}`},
		{"POST", "/api/config/reload", `{}`},
		{"GET", "/api/config", `{}`},
	} {
		w := do(s, req.method, req.path, tok, []byte(req.body))
		require.Equal(t, 200, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, true, body["requiresReload"], req.method+" "+req.path)
	}
	w := do(s, "GET", "/api/health", "")
	var health map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &health))
	assert.Equal(t, "proxy", health["mode"])

	w = do(s, "PUT", "/api/config", tok, []byte(`{"httpPort":0,"mode":"proxy"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var restored map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &restored))
	assert.Equal(t, false, restored["requiresReload"])
}

func TestSourceEditDoesNotOverwriteIdentityOrAcceptEmptyURL(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()
	p := store.Source{ID: store.SourceID("source", "https://example.com/first"), Name: "source", URL: "https://example.com/first", Enabled: true, RefreshInterval: "1h"}
	other := p
	other.ID, other.URL = store.SourceID("source", "https://example.com/other"), "https://example.com/other"
	require.NoError(t, st.SaveSource(ctx, p))
	require.NoError(t, st.SaveSource(ctx, other))
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"url":"https://example.com/other"}`, 409},
		{`{"url":""}`, 400},
		{`{"name":" "}`, 400},
		{`{"refreshInterval":"0h"}`, 400},
	} {
		w := do(s, "PUT", "/api/sources/"+p.ID, tok, []byte(tc.body))
		require.Equal(t, tc.status, w.Code, w.Body.String())
		got, err := st.GetSource(ctx, p.ID)
		require.NoError(t, err)
		assert.Equal(t, p, got)
	}
	w := do(s, "POST", "/api/sources", tok, []byte(`{"name":"source","url":"https://example.com/first"}`))
	require.Equal(t, 409, w.Code, w.Body.String())
}

func TestSourceScheduleDisplayUsesCurrentSettings(t *testing.T) {
	s, st, _, a := newServer(t, func(cfg *config.Config) { cfg.AutoRefresh = true })
	ctx := context.Background()
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	last := time.Now().UTC().Truncate(time.Second)
	src := store.Source{ID: "source", Name: "source", URL: "https://example.com/list", Enabled: true, RefreshInterval: "24h", LastRefresh: last, NextRefresh: last.Add(24 * time.Hour)}
	require.NoError(t, st.SaveSource(ctx, src))
	w := do(s, "PUT", "/api/sources/source", tok, []byte(`{"refreshInterval":"1h"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var edited sourceDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &edited))
	require.NotNil(t, edited.NextRefresh)
	assert.Equal(t, last.Add(time.Hour).Format(time.RFC3339), *edited.NextRefresh)
	w = do(s, "PUT", "/api/config", tok, []byte(`{"autoRefresh":false}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	w = do(s, "GET", "/api/sources", tok)
	var sources []sourceDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sources))
	require.Len(t, sources, 1)
	assert.Nil(t, sources[0].NextRefresh)
}

func TestEnablingAutoRefreshDoesNotRequireRestart(t *testing.T) {
	s, _, _, a := newServer(t, func(cfg *config.Config) { cfg.AutoRefresh = false })
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "PUT", "/api/config", tok, []byte(`{"autoRefresh":true}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, false, result["requiresReload"])
}
