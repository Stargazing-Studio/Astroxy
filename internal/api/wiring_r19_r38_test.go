package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// fullSettingsBody returns a complete Settings JSON body (every field present,
// as the UI sends) with the given overrides applied. Keeping the body complete
// avoids ApplySettings zeroing fields the test does not intend to change.
func fullSettingsBody(over map[string]any) []byte {
	m := map[string]any{
		"systemName":          "Astroxy",
		"logLevel":            "info",
		"enableMetrics":       true,
		"mode":                "proxy",
		"httpPort":            8080,
		"socksPort":           1080,
		"bindAddress":         "0.0.0.0",
		"allowLan":            false,
		"enableMultiPort":     false,
		"portRangeStart":      0,
		"portRangeEnd":        0,
		"strategy":            "round-robin",
		"maxRetries":          3,
		"retryDelay":          1000,
		"healthCheckInterval": 60,
		"healthCheckTimeout":  10,
		"unhealthyThreshold":  3,
		"autoBlacklist":       true,
		"autoRefresh":         true,
		"refreshInterval":     6,
		"refreshOnStartup":    true,
		"enableGeoIP":         true,
		"geoIPDatabase":       "maxmind",
		"preferredRegions":    "Any",
	}
	for k, v := range over {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

// TestMetricsRouteGatedByEnableMetrics verifies R19 item 1: when
// enable_metrics is false the public /api/metrics route is not registered
// (404), and when true it is served.
func TestMetricsRouteGatedByEnableMetrics(t *testing.T) {
	st := store.NewMemStore()

	off := &config.Config{}
	off.ApplyDefaults()
	off.EnableMetrics = false
	sOff := New(st, &fakeScheduler{jobID: "j"}, off, "")
	w := do(sOff, http.MethodGet, "/api/metrics", "")
	assert.Equal(t, http.StatusNotFound, w.Code, "disabled metrics must not expose the route")

	on := &config.Config{}
	on.ApplyDefaults()
	on.EnableMetrics = true
	sOn := New(st, &fakeScheduler{jobID: "j"}, on, "")
	w = do(sOn, http.MethodGet, "/api/metrics", "")
	assert.Equal(t, http.StatusOK, w.Code, "enabled metrics must serve the route")
}

func TestConfigHealthCheckTimeoutDoesNotRequireRestart(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	var resp struct {
		OK             bool `json:"ok"`
		RequiresReload bool `json:"requiresReload"`
	}

	// Baseline save: same body for everything except the timeout value we vary.
	base := []byte(`{"healthCheckTimeout":10}`)
	w := do(s, http.MethodPut, "/api/config", tok, base)
	require.Equal(t, http.StatusOK, w.Code)

	changed := []byte(`{"healthCheckTimeout":25}`)
	w = do(s, http.MethodPut, "/api/config", tok, changed)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.False(t, resp.RequiresReload, "the checker timeout is applied live")

	// Re-saving the same value → no reload.
	w = do(s, http.MethodPut, "/api/config", tok, changed)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.False(t, resp.RequiresReload, "an unchanged healthCheckTimeout must not force a reload")
}

// TestConfigSubTokenReachesLiveGate verifies R38: setting sub_token through the
// Settings DTO makes the running API pick up the new token without a restart
// (obsoleting the old token at the /api/sub gate).
func TestConfigSubTokenReachesLiveGate(t *testing.T) {
	st := store.NewMemStore()
	seed(t, st)

	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	cfg.Auth.SubToken = "old-token"
	cfg.EnableMetrics = true
	a := auth.New("admin", auth.WithTTL(time.Hour))

	var srv *Server
	srv = New(st, &fakeScheduler{jobID: "j"}, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(a),
		WithSubToken(cfg.Auth.SubToken),
		WithConfigSaveHook(func(updated *config.Config) error {
			srv.SetSubToken(updated.Auth.SubToken)
			return nil
		}),
	)
	tok := loginOK(t, srv)

	// The old token is accepted before the change.
	w := do(srv, http.MethodGet, "/api/sub?token=old-token", "")
	require.Equal(t, http.StatusOK, w.Code)

	// Change the token through the Settings DTO.
	body := fullSettingsBody(map[string]any{"subToken": "new-token"})
	w = do(srv, http.MethodPut, "/api/config", tok, body)
	require.Equal(t, http.StatusOK, w.Code)

	// The live gate now rejects the old token and accepts the new one.
	w = do(srv, http.MethodGet, "/api/sub?token=old-token", "")
	require.Equal(t, http.StatusUnauthorized, w.Code, "the old token must be rejected after the save")
	w = do(srv, http.MethodGet, "/api/sub?token=new-token", "")
	require.Equal(t, http.StatusOK, w.Code, "the new token must be accepted without a restart")
}

// TestConfigGetConfigHidesSubTokenFromNonAdmin verifies the token is not echoed
// to a non-admin reader of GET /api/config.
func TestConfigGetConfigHidesSubTokenFromNonAdmin(t *testing.T) {
	s, _, _, a := newServer(t)
	s.cfgMu.Lock()
	s.cfg.Auth.SubToken = "secret-token"
	s.cfgMu.Unlock()
	s.SetSubToken("secret-token")

	viewerTok, _ := issueTestSession(t, s, a, "viewer", string(store.RoleViewer))
	require.NotEmpty(t, viewerTok)

	w := do(s, http.MethodGet, "/api/config", viewerTok)
	require.Equal(t, http.StatusOK, w.Code)
	var got map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
	assert.Nil(t, got["subToken"], "viewer GET /api/config must not leak the subscription token")

	adminTok := loginOK(t, s)
	w = do(s, http.MethodGet, "/api/config", adminTok)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
	assert.Equal(t, "secret-token", got["subToken"], "admin GET /api/config must echo the token")
}
