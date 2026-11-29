package api

import (
	"encoding/json"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOutboundPermissionsSaveAndRestart(t *testing.T) {
	s, _, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	w := do(s, "PUT", "/api/config", token, []byte(`{"outbound":{"proxyAllowedCIDRs":["10.2.0.0/16"],"fetchAllowedCIDRs":["127.0.0.1/32"]}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var saved struct {
		RequiresReload bool `json:"requiresReload"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &saved))
	require.True(t, saved.RequiresReload)
	c, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Equal(t, []string{"10.2.0.0/16"}, c.Outbound.ProxyAllowedCIDRs)
	w = do(s, "PUT", "/api/config", token, []byte(`{"systemName":"other"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, []string{"127.0.0.1/32"}, s.cfg.Outbound.FetchAllowedCIDRs)
	for _, body := range []string{`{"outbound":null}`, `{"outbound":{"proxyAllowedCIDRs":["invalid"]}}`} {
		w = do(s, "PUT", "/api/config", token, []byte(body))
		require.Equal(t, 400, w.Code, w.Body.String())
		require.Equal(t, []string{"10.2.0.0/16"}, s.cfg.Outbound.ProxyAllowedCIDRs)
	}
}

func TestOfflineCleanupGraceConfiguration(t *testing.T) {
	s, _, _, _ := newServer(t)
	token := loginOK(t, s)
	for _, seconds := range []int{0, 3600, 2592000} {
		body, _ := json.Marshal(map[string]any{"cleanup": map[string]any{"offlineGraceSeconds": seconds}})
		w := do(s, "PUT", "/api/config", token, body)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, float64(seconds), s.probes().OfflineCleanupGrace.Seconds())
		loaded, err := config.Load(s.cfgPath)
		require.NoError(t, err)
		require.Equal(t, seconds, loaded.Scheduler.Cleanup.OfflineGraceS)
	}
	for _, body := range []string{`{"cleanup":{"offlineGraceSeconds":1}}`, `{"cleanup":{"offlineGraceSeconds":-1}}`, `{"cleanup":{"offlineGraceSeconds":2592001}}`} {
		require.Equal(t, 400, do(s, "PUT", "/api/config", token, []byte(body)).Code)
	}
}

func TestOperatorCannotExpandOutboundPermissions(t *testing.T) {
	s, _, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "operator", "operator")
	w := do(s, "PUT", "/api/config", token, []byte(`{"outbound":{"proxyAllowedCIDRs":["127.0.0.1/32"]}}`))
	require.Equal(t, 403, w.Code, w.Body.String())
	w = do(s, "PUT", "/api/config", token, []byte(`{"outbound":{"fetchProxy":"http://127.0.0.1:7890"}}`))
	require.Equal(t, 403, w.Code, w.Body.String())
	require.Empty(t, s.cfg.Outbound.ProxyAllowedCIDRs)
	w = do(s, "PUT", "/api/config", token, []byte(`{"outbound":{"allowInsecureProxyTLS":true}}`))
	require.Equal(t, 403, w.Code, w.Body.String())
	w = do(s, "PUT", "/api/config", token, []byte(`{"outbound":{"proxyAllowedCIDRs":[],"fetchAllowedCIDRs":[]},"systemName":"valid edit"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
}

func TestDownloadProxyRoundTripAndRestart(t *testing.T) {
	s, _, _, _ := newServer(t)
	token := loginOK(t, s)
	w := do(s, "PUT", "/api/config", token, []byte(`{"outbound":{"fetchProxy":"http://127.0.0.1:7890"}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"requiresReload":true`)
	loaded, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:7890", loaded.Outbound.FetchProxy)
	w = do(s, "PUT", "/api/config", token, []byte(`{"outbound":{"fetchAllowedCIDRs":["10.2.0.0/16"]}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, "http://127.0.0.1:7890", s.cfg.Outbound.FetchProxy)
	for _, value := range []string{"http://127.0.0.1:0", "http://proxy/path", "ftp://proxy:21", "http://user:secret@proxy:80"} {
		body, _ := json.Marshal(map[string]any{"outbound": map[string]string{"fetchProxy": value}})
		require.Equal(t, 400, do(s, "PUT", "/api/config", token, body).Code)
		require.Equal(t, "http://127.0.0.1:7890", s.cfg.Outbound.FetchProxy)
	}
	w = do(s, "GET", "/api/config", token, nil)
	require.Contains(t, w.Body.String(), `"fetchProxy":"http://127.0.0.1:7890"`)
}

func TestProxyDNSRoundTripPermissionsAndRestart(t *testing.T) {
	s, _, _, auth := newServer(t)
	admin := loginOK(t, s)
	operator, _ := issueTestSession(t, s, auth, "operator", "operator")
	body := []byte(`{"outbound":{"proxyDNS":"https://1.1.1.1/dns-query"}}`)
	require.Equal(t, 403, do(s, "PUT", "/api/config", operator, body).Code)
	w := do(s, "PUT", "/api/config", admin, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"requiresReload":true`)
	loaded, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Equal(t, "https://1.1.1.1/dns-query", loaded.Outbound.ProxyDNS)
	w = do(s, "PUT", "/api/config", admin, []byte(`{"outbound":{"fetchProxy":"direct"}}`))
	require.Equal(t, 200, w.Code)
	require.Equal(t, loaded.Outbound.ProxyDNS, s.cfg.Outbound.ProxyDNS)
	for _, value := range []string{"http://1.1.1.1/dns-query", "https://resolver.example/dns-query", "https://127.0.0.1/dns-query"} {
		b, _ := json.Marshal(map[string]any{"outbound": map[string]string{"proxyDNS": value}})
		require.Equal(t, 400, do(s, "PUT", "/api/config", admin, b).Code)
	}
}

func TestCheckTargetsRoundTripAndValidation(t *testing.T) {
	s, _, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	w := do(s, "PUT", "/api/config", token, []byte(`{"checkTargets":[{"url":"https://check.example/content","status":200,"bodyContains":"healthy"}]}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, "healthy", s.cfg.Checker.Targets[0].BodyContains)
	w = do(s, "PUT", "/api/config", token, []byte(`{"checkTargets":[{"url":"https://check.example/content","status":204,"bodyContains":"impossible"}]}`))
	require.Equal(t, 400, w.Code, w.Body.String())
	require.Equal(t, 200, s.cfg.Checker.Targets[0].Status)
	w = do(s, "PUT", "/api/config", token, []byte(`{"systemName":"other"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Len(t, s.cfg.Checker.Targets, 1)
}
