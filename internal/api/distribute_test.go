package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// fakeKeyManager implements the KeyManager interface for tests. It holds a set
// of API keys that ValidateAPIKey matches against (constant-time compare via
// crypto/subtle, same as the real entry.Service).
type fakeKeyManager struct {
	mu       sync.RWMutex
	keys     []entry.APIKey
	updated  int
	rulesSet int
}

func (f *fakeKeyManager) UpdateAPIKeys(keys []entry.APIKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append([]entry.APIKey(nil), keys...)
	f.updated++
}

func (f *fakeKeyManager) UpdateRules(rules []entry.RuleConfig) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rulesSet++
}

func (f *fakeKeyManager) ValidateAPIKey(presented string) (string, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, k := range f.keys {
		if subtleEqual(k.Key, presented) {
			return k.Name, true
		}
	}
	return "", false
}

// subtleEqual is a constant-time string compare (crypto/subtle.ConstantTimeCompare
// wrapper). We inline it here so the fakeKeyManager does not depend on the entry
// package's unexported constTimeEq.
func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// newDistributeServer builds a fully wired Server with auth enabled + a
// KeyManager carrying the given API keys. The store is pre-seeded with a mix of
// healthy/dead nodes across countries and tiers.
func newDistributeServer(t *testing.T, apiKeys []entry.APIKey) (*Server, store.Store, *fakeKeyManager) {
	t.Helper()
	st := store.NewMemStore()
	sched := &fakeScheduler{jobID: "job-456"}
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	a := auth.New("admin", auth.WithTTL(time.Hour))
	km := &fakeKeyManager{keys: apiKeys}
	s := New(st, sched, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(a),
		WithKeyManager(km),
	)
	return s, st, km
}

// seedDistribute fills the store with a set of healthy + dead nodes across
// countries, tiers, and protocols for distribute endpoint tests.
func seedDistribute(t *testing.T, st store.Store) {
	t.Helper()
	require.NoError(t, st.BulkSave(t.Context(), []model.Proxy{
		{
			ID: model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP), Host: "1.1.1.1", Port: 8080,
			Scheme: model.SchemeHTTP, Country: "US", CountryName: "United States", Alive: true,
			Enabled: true, LatencyMs: 100, Status: model.StatusHealthy, SuccessCount: 10,
			Source: "src1", Name: "US-HTTP-1",
		},
		{
			ID: model.ProxyID("2.2.2.2", 1080, model.SchemeSocks5), Host: "2.2.2.2", Port: 1080,
			Scheme: model.SchemeSocks5, Country: "JP", CountryName: "Japan", Alive: true,
			Enabled: true, LatencyMs: 300, Status: model.StatusHealthy, SuccessCount: 5,
			Source: "src2", Name: "JP-SOCKS5-1",
		},
		{
			ID: model.ProxyID("3.3.3.3", 443, model.SchemeHTTPS), Host: "3.3.3.3", Port: 443,
			Scheme: model.SchemeHTTPS, Country: "US", CountryName: "United States", Alive: true,
			Enabled: true, LatencyMs: 50, Status: model.StatusHealthy, SuccessCount: 20,
			Source: "src1", Name: "US-HTTPS-1",
		},
		{
			ID: model.ProxyID("4.4.4.4", 8388, model.SchemeSS), Host: "4.4.4.4", Port: 8388,
			Scheme: model.SchemeSS, Country: "DE", CountryName: "Germany", Alive: true,
			Enabled: true, LatencyMs: 1800, Status: model.StatusHealthy, SuccessCount: 3,
			Source: "src3", Name: "DE-SS-1",
		},
		{
			ID: model.ProxyID("5.5.5.5", 3128, model.SchemeHTTP), Host: "5.5.5.5", Port: 3128,
			Scheme: model.SchemeHTTP, Country: "US", CountryName: "United States", Alive: false,
			Enabled: true, LatencyMs: 0, Status: model.StatusUnavailable, SuccessCount: 0,
			FailureCount: 5, Source: "src1", Name: "US-HTTP-DEAD",
		},
		{
			ID: model.ProxyID("6.6.6.6", 8080, model.SchemeHTTP), Host: "6.6.6.6", Port: 8080,
			Scheme: model.SchemeHTTP, Country: "CN", CountryName: "China", Alive: true,
			Enabled: false, LatencyMs: 200, Status: model.StatusDisabled, SuccessCount: 1,
			Source: "src4", Name: "CN-DISABLED",
		},
	}))
}

// --- X-API-Key auth ---------------------------------------------------------

// TestDistributeAuthWithAPIKey verifies that X-API-Key matching a configured
// per-client entry key authenticates the request, even without a session token.
func TestDistributeAuthWithAPIKey(t *testing.T) {
	s, st, _ := newDistributeServer(t, []entry.APIKey{
		{Name: "client-a", Key: "key-aaa"},
		{Name: "client-b", Key: "key-bbb"},
	})
	seedDistribute(t, st)

	// Correct key → 200.
	req := httptest.NewRequest("GET", "/api/distribute?count=1", nil)
	req.Header.Set("X-API-Key", "key-bbb")
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// Wrong key → 401.
	req = httptest.NewRequest("GET", "/api/distribute?count=1", nil)
	req.Header.Set("X-API-Key", "wrong-key")
	w = httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// No key at all → 401 (auth is enabled).
	req = httptest.NewRequest("GET", "/api/distribute?count=1", nil)
	w = httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestDistributeAuthWithSessionToken verifies the session token still works
// alongside the X-API-Key path.
func TestDistributeAuthWithSessionToken(t *testing.T) {
	s, st, _ := newDistributeServer(t, []entry.APIKey{{Name: "c", Key: "k"}})
	seedDistribute(t, st)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/distribute?count=1", tok)
	require.Equal(t, http.StatusOK, w.Code)
}

// --- GET /api/distribute (JSON) ---------------------------------------------

// TestDistributeBasic verifies the default (json, round-robin, count=1) call
// returns a single healthy node and the correct total.
func TestDistributeBasic(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Len(t, resp.Nodes, 1)
	// 4 healthy + enabled nodes (US-HTTP-1, JP-SOCKS5-1, US-HTTPS-1, DE-SS-1).
	assert.Equal(t, 4, resp.Total)
}

// TestDistributeCount verifies count returns multiple nodes (deduped by ID).
// Uses round-robin so the selector cycles through distinct candidates; random
// may collide and produce fewer unique nodes after dedup.
func TestDistributeCount(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=3&strategy=round-robin", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	// With 4 candidates and count=3, round-robin returns 3 distinct nodes.
	assert.Len(t, resp.Nodes, 3)
	assert.Equal(t, 4, resp.Total)

	// Verify no duplicate IDs.
	ids := map[string]bool{}
	for _, n := range resp.Nodes {
		assert.False(t, ids[n.ID], "duplicate node ID in response: %s", n.ID)
		ids[n.ID] = true
	}
}

// TestDistributeCountExceedsPool verifies that when count > available, the
// response is capped by the pool size after dedup.
func TestDistributeCountExceedsPool(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=100", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	// 4 unique healthy+enabled nodes — dedup caps at 4 even though count=100.
	assert.Len(t, resp.Nodes, 4)
}

// TestDistributeFilterCountry verifies the country filter narrows candidates.
func TestDistributeFilterCountry(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=10&country=US", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	// US has 2 healthy+enabled nodes (US-HTTP-1, US-HTTPS-1).
	require.Len(t, resp.Nodes, 2)
	assert.Equal(t, 2, resp.Total)
	for _, n := range resp.Nodes {
		assert.Equal(t, "US", n.CountryCode)
	}
}

// TestDistributeFilterTier verifies the tier filter narrows candidates.
func TestDistributeFilterTier(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	// Latencies: US-HTTP-1=100 (ultrafast), JP-SOCKS5-1=300 (fast),
	// US-HTTPS-1=50 (ultrafast), DE-SS-1=1800 (slow).
	w := do(s, "GET", "/api/distribute?count=10&tier=ultrafast", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Len(t, resp.Nodes, 2)
	assert.Equal(t, 2, resp.Total)
	for _, n := range resp.Nodes {
		assert.Equal(t, "ultrafast", n.SpeedTier)
	}
}

// TestDistributeStrategies verifies all five strategies return nodes without
// error. Deterministic strategies (least-latency, least-connections) always
// select the same node, so after dedup they return 1 even when count=2.
func TestDistributeStrategies(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	tests := []struct {
		strategy  string
		minExpect int // dedup may reduce count for deterministic selectors
	}{
		{"round-robin", 2},
		{"random", 1}, // random may pick duplicates; dedup keeps distinct
		{"least-latency", 1},
		{"least-connections", 1},
		{"weighted", 1},
	}
	for _, tt := range tests {
		w := do(s, "GET", "/api/distribute?count=2&strategy="+tt.strategy, tok)
		require.Equal(t, http.StatusOK, w.Code, "strategy %s", tt.strategy)
		var resp distributeResponse
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp), "strategy %s", tt.strategy)
		assert.GreaterOrEqual(t, len(resp.Nodes), tt.minExpect, "strategy %s", tt.strategy)
	}
}

// TestDistributeLeastLatency verifies the least-latency strategy returns the
// lowest-latency node first.
func TestDistributeLeastLatency(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=1&strategy=least-latency", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Len(t, resp.Nodes, 1)
	// US-HTTPS-1 has latency 50ms (the lowest).
	assert.Equal(t, 50, resp.Nodes[0].Latency)
}

// TestDistributeInvalidCount verifies negative/zero count is rejected.
func TestDistributeInvalidCount(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=0", tok)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = do(s, "GET", "/api/distribute?count=-5", tok)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = do(s, "GET", "/api/distribute?count=abc", tok)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestDistributeInvalidFormat verifies an unknown format is rejected.
func TestDistributeInvalidFormat(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?format=xml", tok)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestDistributeFormatClash verifies the clash format returns valid YAML.
func TestDistributeFormatClash(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=2&format=clash", tok)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("content-type"), "text/yaml")
	body := w.Body.String()
	assert.Contains(t, body, "proxies:")
}

// TestDistributeFormatV2Ray verifies the v2ray format returns a base64 blob.
func TestDistributeFormatV2Ray(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=2&format=v2ray", tok)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("content-type"), "text/plain")
	assert.NotEmpty(t, w.Header().Get("subscription-userinfo"))
}

// TestDistributeFormatPlain verifies the plain format returns share-link URIs.
func TestDistributeFormatPlain(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute?count=2&format=plain", tok)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "://")
}

// --- POST /api/distribute/refresh -------------------------------------------

// TestDistributeRefreshWithoutChecker verifies that when no checker is wired,
// the refresh endpoint returns the last-known state.
func TestDistributeRefreshWithoutChecker(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	id := model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP)
	body := `{"ids":["` + id + `"]}`
	w := do(s, "POST", "/api/distribute/refresh", tok, []byte(body))
	require.Equal(t, http.StatusOK, w.Code)
	var resp refreshResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Len(t, resp.Nodes, 1)
	assert.Equal(t, 1, resp.Refreshed)
	assert.Equal(t, id, resp.Nodes[0].ID)
}

// TestDistributeRefreshMissingIDs verifies the endpoint requires ids.
func TestDistributeRefreshMissingIDs(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "POST", "/api/distribute/refresh", tok, []byte(`{"ids":[]}`))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestDistributeRefreshNotFoundIDs verifies that non-existent IDs are silently
// skipped and the response reflects zero refreshed.
func TestDistributeRefreshNotFoundIDs(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	body := `{"ids":["does-not-exist"]}`
	w := do(s, "POST", "/api/distribute/refresh", tok, []byte(body))
	require.Equal(t, http.StatusOK, w.Code)
	var resp refreshResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 0, resp.Refreshed)
	assert.Empty(t, resp.Nodes)
}

// TestDistributeRefreshWithChecker verifies that when a checker is wired, the
// refresh endpoint re-probes the node and persists the updated state.
func TestDistributeRefreshWithChecker(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)

	// Wire a real checker with stub dialer + prober so the probe succeeds and
	// returns a fixed latency.
	s.checker = checker.New(1, 5, "http://probe.test", 1024,
		checker.WithDialer(&distStubDialer{}),
		checker.WithDoer(&distStubDoer{latencyMs: 42}),
	)

	tok := loginOK(t, s)
	id := model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP)
	body := `{"ids":["` + id + `"]}`
	w := do(s, "POST", "/api/distribute/refresh", tok, []byte(body))
	require.Equal(t, http.StatusOK, w.Code)
	var resp refreshResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Len(t, resp.Nodes, 1)
	assert.Equal(t, 1, resp.Refreshed)
	assert.Equal(t, 42, resp.Nodes[0].Latency)
	assert.True(t, resp.Nodes[0].Status == "healthy" || resp.Nodes[0].Status == "", "status=%s", resp.Nodes[0].Status)

	// Verify the updated state was persisted to the store.
	p, err := st.Get(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, 42, p.LatencyMs)
	assert.True(t, p.Alive)
}

// --- GET /api/distribute/stats ----------------------------------------------

// TestDistributeStats verifies the stats endpoint returns correct aggregates.
func TestDistributeStats(t *testing.T) {
	s, st, _ := newDistributeServer(t, nil)
	seedDistribute(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute/stats", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeStatsResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	// 4 healthy+enabled nodes.
	assert.Equal(t, 4, resp.TotalAvailable)

	// Countries: US=2, JP=1, DE=1 (CN is disabled, excluded).
	assert.Equal(t, 2, resp.ByCountry["US"])
	assert.Equal(t, 1, resp.ByCountry["JP"])
	assert.Equal(t, 1, resp.ByCountry["DE"])
	assert.Equal(t, 0, resp.ByCountry["CN"])

	// Protocols: HTTP=1, SOCKS5=1, HTTPS=1, SS=1.
	assert.Equal(t, 1, resp.ByProtocol["HTTP"])
	assert.Equal(t, 1, resp.ByProtocol["SOCKS5"])
	assert.Equal(t, 1, resp.ByProtocol["HTTPS"])
	assert.Equal(t, 1, resp.ByProtocol["SS"])

	// Tiers: ultrafast=2 (50ms, 100ms), fast=1 (300ms), slow=1 (1800ms).
	assert.Equal(t, 2, resp.ByTier["ultrafast"])
	assert.Equal(t, 1, resp.ByTier["fast"])
	assert.Equal(t, 1, resp.ByTier["slow"])
}

// TestDistributeStatsEmpty verifies stats on an empty store returns zeros.
func TestDistributeStatsEmpty(t *testing.T) {
	s, _, _ := newDistributeServer(t, nil)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/distribute/stats", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp distributeStatsResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 0, resp.TotalAvailable)
}

// --- auth parity ------------------------------------------------------------

// TestDistributeNoAuthRejects verifies the endpoints are behind auth.
func TestDistributeNoAuthRejects(t *testing.T) {
	s, _, _ := newDistributeServer(t, nil)
	// No token, no X-API-Key.
	w := do(s, "GET", "/api/distribute", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w = do(s, "GET", "/api/distribute/stats", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w = do(s, "POST", "/api/distribute/refresh", "", []byte(`{"ids":["x"]}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestDistributeAPIKeyAlsoWorksForStats verifies X-API-Key works on all three
// distribute endpoints, not just the main one.
func TestDistributeAPIKeyAlsoWorksForStats(t *testing.T) {
	s, st, _ := newDistributeServer(t, []entry.APIKey{{Name: "c", Key: "secret"}})
	seedDistribute(t, st)

	for _, target := range []string{"/api/distribute?count=1", "/api/distribute/stats"} {
		req := httptest.NewRequest("GET", target, nil)
		req.Header.Set("X-API-Key", "secret")
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, "target: %s", target)
	}

	// Refresh endpoint with X-API-Key.
	req := httptest.NewRequest("POST", "/api/distribute/refresh", strings.NewReader(`{"ids":["x"]}`))
	req.Header.Set("X-API-Key", "secret")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// --- checker stubs (for refresh-with-checker test) --------------------------

// distStubDialer is a checker.Dialer that always succeeds (the proxy host is
// TCP-reachable).
type distStubDialer struct{}

func (distStubDialer) DialContext(_ context.Context, _ string, _ string, _ time.Duration) (net.Conn, error) {
	return &distPipeConn{}, nil
}

// distPipeConn is a trivial net.Conn that satisfies the interface without a real
// socket.
type distPipeConn struct{}

func (*distPipeConn) Read(b []byte) (int, error)  { return 0, nil }
func (*distPipeConn) Write(b []byte) (int, error) { return len(b), nil }
func (*distPipeConn) Close() error                 { return nil }
func (*distPipeConn) LocalAddr() net.Addr          { return nil }
func (*distPipeConn) RemoteAddr() net.Addr         { return nil }
func (*distPipeConn) SetDeadline(time.Time) error      { return nil }
func (*distPipeConn) SetReadDeadline(time.Time) error  { return nil }
func (*distPipeConn) SetWriteDeadline(time.Time) error { return nil }

// distStubDoer is a checker.Prober + Measurer that returns a fixed latency for
// every probe and a fixed byte count for every measure. It implements both
// interfaces so it can be wired via checker.WithDoer.
type distStubDoer struct {
	latencyMs int
}

func (d *distStubDoer) Probe(_ context.Context, _ model.Proxy, _ string, _ time.Duration) (checker.Result, error) {
	return checker.Result{LatencyMs: d.latencyMs, Headers: http.Header{}}, nil
}

func (d *distStubDoer) Measure(_ context.Context, _ model.Proxy, _ string, _ int, _ time.Duration) (int, error) {
	return 4096, nil
}
