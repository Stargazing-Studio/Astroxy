package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// newServerNoAuth builds a Server with a mem store + fake scheduler and NO auth
// (sub routes are public), so sub tests don't need login. Useful for sub/sort
// tests that only exercise the /api/sub* endpoints. A shared subToken is wired
// because /api/sub and /api/sub/merge are fail-closed without one.
const extTestSubToken = "ext-test-sub-token"

func newServerNoAuth(t *testing.T) *Server {
	t.Helper()
	st := store.NewMemStore()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	return New(st, &fakeScheduler{jobID: "job-1"}, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithSubToken(extTestSubToken))
}

// seedMultiProtocol fills the store with one alive node per protocol so
// protocol-filter and protocolLabel coverage exercises every branch.
func seedMultiProtocol(t *testing.T, s store.Store) {
	t.Helper()
	now := time.Now()
	protos := []struct {
		name, scheme string
	}{
		{"http", model.SchemeHTTP}, {"https", model.SchemeHTTPS},
		{"socks5", model.SchemeSocks5}, {"socks4", model.SchemeSocks4},
		{"ss", model.SchemeSS}, {"vmess", model.SchemeVMess},
		{"trojan", model.SchemeTrojan}, {"vless", model.SchemeVLESS},
		{"tuic", model.SchemeTUIC}, {"hy2", model.SchemeHysteria2},
		{"anytls", model.SchemeAnyTLS},
	}
	ps := make([]model.Proxy, 0, len(protos))
	for i, p := range protos {
		host := p.name + ".example"
		ps = append(ps, model.Proxy{
			ID:   model.ProxyID(host, 1000+i, p.scheme),
			Host: host, Port: 1000 + i, Scheme: p.scheme,
			Country: "US", CountryName: "United States", Alive: true,
			Enabled: true, LastCheck: now, LatencyMs: 100, Status: model.StatusHealthy,
			Source: "src", Name: strings.ToUpper(p.name),
		})
	}
	require.NoError(t, s.BulkSave(context.Background(), ps))
}

// seedByCountryLatency seeds nodes with known countries + latencies for sort
// tests.
func seedByCountryLatency(t *testing.T, s store.Store) {
	t.Helper()
	now := time.Now()
	require.NoError(t, s.BulkSave(context.Background(), []model.Proxy{
		{ID: model.ProxyID("1.1.1.1", 80, model.SchemeHTTP), Host: "1.1.1.1", Port: 80,
			Scheme: model.SchemeHTTP, Country: "US", CountryName: "United States", Alive: true,
			Enabled: true, LastCheck: now, LatencyMs: 100, Status: model.StatusHealthy, IPQualityScore: 90, Name: "US-1"},
		{ID: model.ProxyID("2.2.2.2", 80, model.SchemeHTTP), Host: "2.2.2.2", Port: 80,
			Scheme: model.SchemeHTTP, Country: "JP", CountryName: "Japan", Alive: true,
			Enabled: true, LastCheck: now, LatencyMs: 50, Status: model.StatusHealthy, IPQualityScore: 50, Name: "JP-1"},
		{ID: model.ProxyID("3.3.3.3", 80, model.SchemeHTTP), Host: "3.3.3.3", Port: 80,
			Scheme: model.SchemeHTTP, Country: "CN", CountryName: "China", Alive: true,
			Enabled: true, LastCheck: now, LatencyMs: 300, Status: model.StatusHealthy, IPQualityScore: 90, Name: "CN-1"},
	}))
}

// --- api B2: schemeFromProtocol + protocolLabel -------------------------------

func TestSchemeFromProtocolAllProtocols(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", ""}, {"http", model.SchemeHTTP}, {"HTTP", model.SchemeHTTP},
		{"https", model.SchemeHTTPS}, {"socks5", model.SchemeSocks5},
		{"socks4", model.SchemeSocks4}, {"ss", model.SchemeSS},
		{"vmess", model.SchemeVMess}, {"trojan", model.SchemeTrojan},
		{"vless", model.SchemeVLESS}, {"VLESS", model.SchemeVLESS},
		{"tuic", model.SchemeTUIC}, {"hysteria2", model.SchemeHysteria2},
		{"hy2", model.SchemeHysteria2}, {"anytls", model.SchemeAnyTLS},
		{"unknown", ""},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, schemeFromProtocol(c.in), "schemeFromProtocol(%q)", c.in)
	}
}

func TestProtocolLabelAllProtocols(t *testing.T) {
	cases := []struct {
		scheme, want string
	}{
		{model.SchemeHTTP, "HTTP"}, {model.SchemeHTTPS, "HTTPS"},
		{model.SchemeSocks5, "SOCKS5"}, {model.SchemeSocks4, "SOCKS4"},
		{model.SchemeSS, "SS"}, {model.SchemeVMess, "VMess"},
		{model.SchemeTrojan, "Trojan"}, {model.SchemeVLESS, "VLESS"},
		{model.SchemeTUIC, "TUIC"}, {model.SchemeHysteria2, "Hysteria2"},
		{model.SchemeAnyTLS, "AnyTLS"},
		{"unknown-scheme", "unknown-scheme"}, // pass-through
	}
	for _, c := range cases {
		assert.Equal(t, c.want, protocolLabel(c.scheme), "protocolLabel(%q)", c.scheme)
	}
}

// TestNodesFilterByProtocol verifies ?protocol= works for every supported
// protocol (the B2 regression: vless/tuic/hy2/anytls returned 0 before).
func TestNodesFilterByProtocol(t *testing.T) {
	s, st, _, _ := newServer(t)
	seedMultiProtocol(t, st)
	tok := loginOK(t, s)

	for _, proto := range []string{"vless", "tuic", "hysteria2", "hy2", "anytls", "ss", "vmess", "trojan", "http", "socks5"} {
		w := do(s, "GET", "/api/nodes?protocol="+proto, tok)
		require.Equal(t, http.StatusOK, w.Code, "protocol=%s body=%s", proto, w.Body.String())
		var resp struct {
			Items []nodeDTO `json:"items"`
			Total int       `json:"total"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp), "protocol=%s", proto)
		require.Equal(t, 1, resp.Total, "protocol=%s should match exactly 1 node", proto)
		require.Len(t, resp.Items, 1)
	}
}

// --- sortNodes (items 24, 25) -------------------------------------------------

func TestSortNodesKeysAndDir(t *testing.T) {
	// Proxies (in input order): b/B, a/A, c/C. IDs are lower-case, Names upper.
	ps := []model.Proxy{
		{ID: "b", Name: "B", Status: model.StatusHealthy, LatencyMs: 100, SuccessCount: 9, FailureCount: 1, Country: "JP"},
		{ID: "a", Name: "A", Status: model.StatusUnavailable, LatencyMs: 50, SuccessCount: 1, FailureCount: 9, Country: "US"},
		{ID: "c", Name: "C", Status: model.StatusHealthy, LatencyMs: 300, SuccessCount: 5, FailureCount: 5, Country: "CN"},
	}

	// name asc → DisplayName A,B,C → IDs a,b,c.
	assert.Equal(t, "a", sortedName(ps, "name", ""))
	// name desc → C,B,A → IDs c,b,a.
	assert.Equal(t, "c", sortedName(ps, "name", "desc"))
	// latency asc = 50 (a).
	assert.Equal(t, "a", sortedName(ps, "latency", ""))
	// status asc: healthy(b,c) before unavailable(a); stable keeps b before c.
	assert.Equal(t, "b", sortedName(ps, "status", ""))
	// successRate asc: a=0.1 < c=0.5 < b=0.9.
	assert.Equal(t, "a", sortedName(ps, "successRate", ""))
	// country asc: CN(c) < JP(b) < US(a).
	assert.Equal(t, "c", sortedName(ps, "country", ""))
	// unknown sortKey falls back to ID asc.
	assert.Equal(t, "a", sortedName(ps, "nonsense", ""))
}

func sortedName(ps []model.Proxy, key, dir string) string {
	out := append([]model.Proxy{}, ps...)
	sortNodes(out, key, dir)
	return out[0].ID
}

// --- parsePage (item 27) -----------------------------------------------------

func TestParsePageBounds(t *testing.T) {
	cases := []struct {
		page, size string
		p, s       int
	}{
		{"0", "0", 1, 25},     // zero → defaults
		{"", "", 1, 25},       // missing → defaults
		{"-1", "-5", 1, 25},   // negative → defaults
		{"1", "501", 1, 500},  // size clamped to max 500
		{"2", "10", 2, 10},    // normal
		{"abc", "xyz", 1, 25}, // non-numeric → defaults
	}
	for _, c := range cases {
		p, s := parsePage(c.page, c.size)
		assert.Equal(t, c.p, p, "page=%q size=%q", c.page, c.size)
		assert.Equal(t, c.s, s, "page=%q size=%q", c.page, c.size)
	}
}

// --- nodeDTOWithMetrics nil metrics (item 23) ---------------------------------

func TestNodeDTOWithMetricsNilMetrics(t *testing.T) {
	p := model.Proxy{
		ID: "x", Host: "h", Port: 80, Scheme: model.SchemeHTTP,
		Name: "N", Country: "US", CountryName: "United States",
		Alive: true, LatencyMs: 100, Status: model.StatusHealthy,
		SuccessCount: 5, FailureCount: 1, Enabled: true,
	}
	d := nodeDTOWithMetrics(p, nil)
	assert.Equal(t, "x", d.ID)
	assert.Equal(t, 5, d.SuccessCount, "probe survival from model")
	assert.Equal(t, 0, d.ForwardSuccessCount, "nil metrics → forward counts stay 0")
	assert.Equal(t, 0, d.ForwardFailureCount, "nil metrics → forward counts stay 0")
}

// --- handleNodeCreate edge cases (item 28) -----------------------------------

func TestHandleNodeCreateEdgeCases(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	// Missing host+port → 400.
	w := do(s, "POST", "/api/nodes", tok, []byte(`{"name":"x"}`))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// enabled:false → node created but disabled (probe status, not enabled).
	w = do(s, "POST", "/api/nodes", tok, []byte(`{"name":"manual-2","protocol":"HTTP","host":"9.9.9.9","port":8080,"enabled":false}`))
	require.Equal(t, http.StatusCreated, w.Code)
	var n nodeDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "manual-2", n.Name)
}

// --- handleSourceRefresh error pass-through (item 29) ------------------------

func TestHandleSourceRefreshError(t *testing.T) {
	s, _, sched, _ := newServer(t)
	tok := loginOK(t, s)
	// Make the fake scheduler return an error so the handler emits 500.
	sched.mu.Lock()
	sched.err = errSentinel{}
	sched.mu.Unlock()
	defer func() {
		sched.mu.Lock()
		sched.err = nil
		sched.mu.Unlock()
	}()
	w := do(s, "POST", "/api/sources/missing/refresh", tok)
	require.Equal(t, http.StatusInternalServerError, w.Code)
}

// errSentinel is a sentinel error for the source-refresh error path.
type errSentinel struct{}

func (errSentinel) Error() string { return "no source manager" }

// --- sourceStatus branches (item 30) -----------------------------------------

func TestSourceStatusBranches(t *testing.T) {
	// Disabled → "disabled" (not "error": a disabled source is intentionally off,
	// not failing).
	assert.Equal(t, "disabled", sourceStatus(store.Source{Enabled: false}))
	// Enabled with LastError → "error".
	assert.Equal(t, "error", sourceStatus(store.Source{Enabled: true, LastError: "boom"}))
	// Enabled, no error → "active".
	assert.Equal(t, "active", sourceStatus(store.Source{Enabled: true}))
}

// --- sub.go tests (items 9-22) -----------------------------------------------

func TestSubSortQuality(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=plain&sort=quality&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	lines := nonEmptyLines(w.Body.String())
	require.Len(t, lines, 3)
	// Highest IPQualityScore first: 90 (US-1 or CN-1, both score 90), tie
	// broken by latency → US-1 (100) before CN-1 (300).
	require.NotEmpty(t, lines[0])
	assert.Contains(t, lines[0], "1.1.1.1", "highest quality + lowest latency first")
}

func TestSubSortCountry(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=plain&sort=country&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	lines := nonEmptyLines(w.Body.String())
	require.Len(t, lines, 3)
	// Alphabetical by country: CN < JP < US. Hosts identify their country.
	assert.Contains(t, lines[0], "3.3.3.3", "CN first alphabetically")
	assert.Contains(t, lines[1], "2.2.2.2", "JP second")
	assert.Contains(t, lines[2], "1.1.1.1", "US third")
}

func TestSubLimitBounds(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)

	// limit=0 → no cap, all 3 returned.
	w := do(s, "GET", "/api/sub?format=plain&limit=0&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 3)

	// limit negative → treated as no cap.
	w = do(s, "GET", "/api/sub?format=plain&limit=-5&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 3)

	// limit non-numeric → treated as no cap.
	w = do(s, "GET", "/api/sub?format=plain&limit=abc&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 3)

	// limit > len → returns all.
	w = do(s, "GET", "/api/sub?format=plain&limit=100&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 3)
}

func TestSubLimitCapsCount(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=plain&limit=2&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 2)
}

func TestSubTokenGateEdgeCases(t *testing.T) {
	st := store.NewMemStore()
	seedByCountryLatency(t, st)
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	s := New(st, &fakeScheduler{jobID: "j"}, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithSubToken("S3cr3t!Token#1"),
	)
	// Empty token → 401.
	w := do(s, "GET", "/api/sub?format=plain", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	// Wrong token → 401.
	w = do(s, "GET", "/api/sub?format=plain&token=nope", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	// Wrong case → 401 (exact match required).
	w = do(s, "GET", "/api/sub?format=plain&token=s3cr3t!token#1", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	// Exact token with special chars (URL-encoded #) → 200.
	w = do(s, "GET", "/api/sub?format=plain&token=S3cr3t!Token%231", "")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestSubV2RayProfileTitleBase64(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=v2ray&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	title := w.Header().Get("profile-title")
	require.NotEmpty(t, title)
	// Must be valid standard base64 of "Astroxy".
	dec, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(title, "base64:"))
	require.NoError(t, err)
	assert.Equal(t, "Astroxy", string(dec))
}

func TestSubMetaContent(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub/meta", "")
	require.Equal(t, http.StatusOK, w.Code)
	var meta struct {
		Groups []map[string]any `json:"groups"`
		Stats  map[string]any   `json:"stats"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&meta))
	require.NotEmpty(t, meta.Groups)
	// ALL group present with the total.
	all := meta.Groups[0]
	assert.Equal(t, "ALL", all["name"])
	assert.EqualValues(t, 3, all["count"])
	// Stats breakdowns populated.
	stats := meta.Stats
	require.NotNil(t, stats)
	byCountry, _ := stats["byCountry"].(map[string]any)
	require.NotNil(t, byCountry)
	assert.EqualValues(t, 1, byCountry["US"])
	assert.EqualValues(t, 1, byCountry["JP"])
	assert.EqualValues(t, 1, byCountry["CN"])
	byTier, _ := stats["byTier"].(map[string]any)
	require.NotNil(t, byTier)
	assert.NotEmpty(t, byTier)
	byScheme, _ := stats["byScheme"].(map[string]any)
	require.NotNil(t, byScheme)
	assert.EqualValues(t, 3, byScheme[model.SchemeHTTP])
}

// TestSubMetaTierGroups verifies tier groups appear in the canonical order and
// only for tiers that actually have nodes.
func TestSubMetaTierGroups(t *testing.T) {
	s := newServerNoAuth(t)
	// Latencies 50/100/300 → ultrafast(50), ultrafast(100), fast(300).
	// So only ultrafast + fast appear, in that order.
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub/meta", "")
	require.Equal(t, http.StatusOK, w.Code)
	var meta struct {
		Groups []map[string]any `json:"groups"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&meta))
	// Collect tier group names in order.
	var tierNames []string
	for _, g := range meta.Groups {
		if name, ok := g["name"].(string); ok && strings.HasPrefix(name, "tier-") {
			tierNames = append(tierNames, name)
		}
	}
	// Tier order must follow the canonical slice: ultrafast, fast, medium,
	// slow, auto — only present tiers appear, in that order.
	require.NotEmpty(t, tierNames)
	for i := 1; i < len(tierNames); i++ {
		prev := tierNameRank(tierNames[i-1])
		cur := tierNameRank(tierNames[i])
		require.GreaterOrEqual(t, cur, prev, "tier groups out of order: %v", tierNames)
	}
}

func tierNameRank(name string) int {
	switch strings.TrimPrefix(name, "tier-") {
	case model.TierUltraFast:
		return 0
	case model.TierFast:
		return 1
	case model.TierMedium:
		return 2
	case model.TierSlow:
		return 3
	case model.TierAuto:
		return 4
	}
	return 5
}

func TestFilterByGroupTier(t *testing.T) {
	ps := []model.Proxy{
		{ID: "a", Host: "a", Port: 80, Scheme: model.SchemeHTTP, LatencyMs: 50, Country: "US"},   // ultrafast
		{ID: "b", Host: "b", Port: 80, Scheme: model.SchemeHTTP, LatencyMs: 400, Country: "JP"},  // fast
		{ID: "c", Host: "c", Port: 80, Scheme: model.SchemeHTTP, LatencyMs: 2000, Country: "CN"}, // slow
	}
	// group=tier-fast.
	out := filterByGroup(ps, "tier-fast")
	require.Len(t, out, 1)
	assert.Equal(t, "b", out[0].ID)

	// group=tier-ultrafast.
	out = filterByGroup(ps, "tier-ultrafast")
	require.Len(t, out, 1)
	assert.Equal(t, "a", out[0].ID)

	// group=country-US (case-insensitive).
	out = filterByGroup(ps, "country-us")
	require.Len(t, out, 1)
	assert.Equal(t, "a", out[0].ID)
}

func TestFilterByTier(t *testing.T) {
	ps := []model.Proxy{
		{ID: "a", LatencyMs: 50},   // ultrafast
		{ID: "b", LatencyMs: 400},  // fast
		{ID: "c", LatencyMs: 2000}, // slow
	}
	out := filterByTier(ps, model.TierFast)
	require.Len(t, out, 1)
	assert.Equal(t, "b", out[0].ID)
}

func TestHandleSubCountryTierGroupCombo(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	// country=US + tier=fast: the US node has latency 100 (<200 = ultrafast),
	// so tier=fast returns 0 US nodes.
	w := do(s, "GET", "/api/sub?format=plain&country=US&tier=fast&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, nonEmptyLines(w.Body.String()))
	// country=US + tier=ultrafast → 1.
	w = do(s, "GET", "/api/sub?format=plain&country=US&tier=ultrafast&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 1)
}

func TestHandleSubAliveFalseIncludesDead(t *testing.T) {
	s := newServerNoAuth(t)
	now := time.Now()
	require.NoError(t, s.store.BulkSave(context.Background(), []model.Proxy{
		{ID: model.ProxyID("a", 80, model.SchemeHTTP), Host: "a", Port: 80, Scheme: model.SchemeHTTP,
			Alive: true, Enabled: true, LastCheck: now, LatencyMs: 100, Country: "US"},
		{ID: model.ProxyID("b", 80, model.SchemeHTTP), Host: "b", Port: 80, Scheme: model.SchemeHTTP,
			Alive: false, Enabled: true, LastCheck: now, LatencyMs: 0, Country: "US", Status: model.StatusUnavailable},
	}))
	// Default (alive=true) → only the alive one.
	w := do(s, "GET", "/api/sub?format=plain&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 1)
	// alive=false → both.
	w = do(s, "GET", "/api/sub?format=plain&alive=false&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 2)
}

func TestHandleSubUnknownFormat400(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=xml&token="+extTestSubToken, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestSubSurge verifies the Surge format emits a [Proxy] section header and
// per-node lines in the Surge "Name = type,host,port,..." form. The seeded
// HTTP/SOCKS5 nodes are supported by Surge, so they must appear; unsupported
// protocols are silently skipped.
func TestSubSurge(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=surge&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("content-type"), "text/plain")
	assert.Empty(t, w.Header().Get("subscription-userinfo"))
	body := w.Body.String()
	assert.True(t, strings.HasPrefix(body, "[Proxy]\n"), "Surge body must start with [Proxy] header")
	// Each non-empty node line uses the Surge "Name = type,..." form.
	for _, l := range nonEmptyLines(strings.TrimPrefix(body, "[Proxy]\n")) {
		assert.Contains(t, l, " = ", "Surge node line must be Name = type,...: %s", l)
	}
	// The three seeded HTTP nodes are supported by Surge and must appear.
	require.GreaterOrEqual(t, len(nonEmptyLines(strings.TrimPrefix(body, "[Proxy]\n"))), 1)
}

// TestSubQuantumult verifies the QuantumultX format emits a [server_local]
// section header and per-node lines ending with ", tag=Name".
func TestSubQuantumult(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=quantumult&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("content-type"), "text/plain")
	assert.Empty(t, w.Header().Get("subscription-userinfo"))
	body := w.Body.String()
	assert.True(t, strings.HasPrefix(body, "[server_local]\n"),
		"QuantumultX body must start with [server_local] header")
	for _, l := range nonEmptyLines(strings.TrimPrefix(body, "[server_local]\n")) {
		assert.Contains(t, l, ", tag=", "QuanX node line must end with tag=Name: %s", l)
	}
}

// TestSubLoon verifies the Loon format emits a [Proxy] section header and
// per-node lines in the Loon "Name = type,..." form.
func TestSubLoon(t *testing.T) {
	s := newServerNoAuth(t)
	seedByCountryLatency(t, s.store)
	w := do(s, "GET", "/api/sub?format=loon&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("content-type"), "text/plain")
	assert.Empty(t, w.Header().Get("subscription-userinfo"))
	body := w.Body.String()
	assert.True(t, strings.HasPrefix(body, "[Proxy]\n"), "Loon body must start with [Proxy] header")
	for _, l := range nonEmptyLines(strings.TrimPrefix(body, "[Proxy]\n")) {
		assert.Contains(t, l, " = ", "Loon node line must be Name = type,...: %s", l)
	}
}

// TestSubSurgeMultiProtocol verifies that when multiple protocols are seeded,
// only the protocols Surge supports are emitted and the others are skipped.
func TestSubSurgeMultiProtocol(t *testing.T) {
	s := newServerNoAuth(t)
	seedMultiProtocol(t, s.store)
	w := do(s, "GET", "/api/sub?format=surge&alive=false&token="+extTestSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.True(t, strings.HasPrefix(body, "[Proxy]\n"))
	lines := nonEmptyLines(strings.TrimPrefix(body, "[Proxy]\n"))
	// Surge supports http, https, socks5, ss, vmess, trojan (6 of 11 seeded).
	require.Len(t, lines, 6)
	for _, l := range lines {
		// Each Surge line must be Name = type,...
		assert.Contains(t, l, " = ", "line: %s", l)
	}
	// Spot-check the ss line carries the encrypt-method field.
	var ssFound bool
	for _, l := range lines {
		if strings.Contains(l, " = ss,") {
			ssFound = true
			assert.Contains(t, l, "encrypt-method=")
		}
	}
	assert.True(t, ssFound, "ss node missing from Surge output")
}

func TestHandleGroupsByRegion(t *testing.T) {
	s, st, _, _ := newServer(t)
	seedByCountryLatency(t, st)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/groups?by=region", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var groups []map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&groups))
	// geo.Regions is non-empty and the output has one entry per region.
	require.NotEmpty(t, groups)
	// US+JP+CN nodes map to known regions; at least one region has count > 0.
	var hasNode bool
	for _, g := range groups {
		if c, _ := g["count"].(float64); c > 0 {
			hasNode = true
			break
		}
	}
	assert.True(t, hasNode, "expected at least one region with nodes")
}

func TestHandleGroupsByTier(t *testing.T) {
	s, st, _, _ := newServer(t)
	seedByCountryLatency(t, st)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/groups?by=tier", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var groups []map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&groups))
	// Exactly 5 tiers in canonical order.
	require.Len(t, groups, 5)
	assert.Equal(t, "ultrafast", groups[0]["tier"])
	assert.Equal(t, "auto", groups[4]["tier"])
}

// --- helpers -----------------------------------------------------------------

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
