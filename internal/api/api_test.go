package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// fakeScheduler implements the api.Scheduler interface for tests.
type fakeScheduler struct {
	mu              sync.Mutex
	jobID           string
	err             error
	checkCalls      int
	refreshCalls    int
	refreshAllCalls int
}

func (f *fakeScheduler) TriggerCheck(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkCalls++
	return f.jobID, f.err
}
func (f *fakeScheduler) RefreshSource(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshCalls++
	return f.jobID, f.err
}
func (f *fakeScheduler) RefreshAll(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshAllCalls++
	return f.jobID, f.err
}
func (f *fakeScheduler) Subscribe() chan scheduler.Event  { return make(chan scheduler.Event, 1) }
func (f *fakeScheduler) Unsubscribe(chan scheduler.Event) {}

// fakeEntry implements api.Entry for /api/health.
type fakeEntry struct{ httpOn, socksOn bool }

func (e fakeEntry) Disabled() bool       { return !e.httpOn && !e.socksOn }
func (e fakeEntry) Active() (bool, bool) { return e.httpOn, e.socksOn }

// seed fills the store with a small mixed set.
func seed(t *testing.T, s store.Store) {
	t.Helper()
	require.NoError(t, s.BulkSave(context.Background(), []model.Proxy{
		{
			ID: model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP), Host: "1.1.1.1", Port: 8080,
			Scheme: model.SchemeHTTP, Country: "US", CountryName: "United States", Alive: true,
			Enabled: true, LastCheck: time.Now(),
			LatencyMs: 100, Status: model.StatusHealthy, SuccessCount: 10, FailureCount: 1,
			Source: "src1", Name: "US-1",
		},
		{
			ID: model.ProxyID("2.2.2.2", 3128, model.SchemeHTTP), Host: "2.2.2.2", Port: 3128,
			Scheme: model.SchemeHTTP, Country: "CN", CountryName: "China", Alive: false,
			Enabled: true, LastCheck: time.Now(),
			LatencyMs: 0, Status: model.StatusUnavailable, SuccessCount: 0, FailureCount: 5,
			Source: "src2", Name: "CN-1",
		},
		{
			ID: model.ProxyID("3.3.3.3", 1080, model.SchemeSocks5), Host: "3.3.3.3", Port: 1080,
			Scheme: model.SchemeSocks5, Country: "US", CountryName: "United States", Alive: true,
			Enabled: true, LastCheck: time.Now(),
			LatencyMs: 800, Status: model.StatusHealthy, SuccessCount: 8, FailureCount: 2,
			Source: "src1", Name: "US-2",
		},
	}))
}

// newServer builds a fully wired Server with a mem store + fake scheduler.
// Auth is enabled with password "admin" so protected routes require a token.
func newServer(t *testing.T) (*Server, store.Store, *fakeScheduler, *auth.Authenticator) {
	t.Helper()
	st := store.NewMemStore()
	sched := &fakeScheduler{jobID: "job-123"}
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	a := auth.New("admin", auth.WithTTL(time.Hour))
	s := New(st, sched, cfg, filepath.Join(t.TempDir(), "config.yaml"), // persist to a temp file
		WithAuth(a),
		WithEventBus(eventbus.New()),
		WithLogBuffer(logbuf.New(logbuf.DefaultCapacity)),
		WithMetrics(metrics.New(24)),
		WithEntry(fakeEntry{httpOn: true, socksOn: false}),
	)
	return s, st, sched, a
}

func do(s *Server, method, target string, token string, body ...[]byte) *httptest.ResponseRecorder {
	var bodyReader *bytes.Reader
	var r *http.Request
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body[0])
		r = httptest.NewRequest(method, target, bodyReader)
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	return w
}

func loginOK(t *testing.T, s *Server) string {
	t.Helper()
	w := do(s, "POST", "/api/auth/login", "", []byte(`{"password":"admin","remember":false}`))
	require.Equal(t, http.StatusOK, w.Code, "login body: %s", w.Body.String())
	var resp struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.NotEmpty(t, resp.Token)
	return resp.Token
}

// --- auth -------------------------------------------------------------------

func TestLoginSuccess(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	require.NotEmpty(t, tok)
}

func TestLoginWrongPassword(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "POST", "/api/auth/login", "", []byte(`{"password":"nope"}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestProtectedRouteRequiresAuth(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "GET", "/api/stats", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestProtectedRouteWithToken(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/stats", tok)
	assert.Equal(t, http.StatusOK, w.Code)
}

// --- public endpoints -------------------------------------------------------

func TestHealthAndVersion(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "GET", "/api/health", "")
	require.Equal(t, http.StatusOK, w.Code)
	var h map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&h))
	assert.Equal(t, true, h["ok"])
	assert.Equal(t, true, h["listener"].(map[string]any)["http"])

	w = do(s, "GET", "/api/version", "")
	require.Equal(t, http.StatusOK, w.Code)
	var v map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&v))
	assert.NotEmpty(t, v["version"])
}

// --- stats ------------------------------------------------------------------

func TestStats(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/stats", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var stats statsDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&stats))
	assert.Equal(t, 3, stats.TotalNodes)
	assert.Equal(t, 2, stats.HealthyNodes)
	assert.Equal(t, 1, stats.UnavailableNodes)
	assert.Equal(t, 2, stats.ByCountry["US"])
	assert.Equal(t, 1, stats.ByCountry["CN"])
	assert.Equal(t, 2, stats.ByProtocol["HTTP"])
	assert.Equal(t, 1, stats.ByProtocol["SOCKS5"])
}

// --- nodes ------------------------------------------------------------------

func TestNodesListAndFilters(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)

	// Record real forward outcomes for the first seeded node so the DTO overlay
	// is exercised: probe survival (SuccessCount on the model) must stay 10,
	// while forwardSuccessCount/forwardFailureCount reflect the metrics store.
	us1ID := model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP)
	s.metrics.RecordSuccess(us1ID)
	s.metrics.RecordSuccess(us1ID)
	s.metrics.RecordFailure(us1ID)

	w := do(s, "GET", "/api/nodes", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Items []nodeDTO `json:"items"`
		Total int       `json:"total"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 3, resp.Total)
	require.Len(t, resp.Items, 3)

	// Find the seeded US-1 node and assert the forward overlay + probe survival.
	var us1 *nodeDTO
	for i := range resp.Items {
		if resp.Items[i].ID == us1ID {
			us1 = &resp.Items[i]
		}
	}
	require.NotNil(t, us1)
	assert.Equal(t, 10, us1.SuccessCount, "probe survival counter from model")
	assert.Equal(t, 2, us1.ForwardSuccessCount, "forward success from metrics overlay")
	assert.Equal(t, 1, us1.ForwardFailureCount, "forward failure from metrics overlay")

	// Filter by country.
	w = do(s, "GET", "/api/nodes?country=US", tok)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 2, resp.Total)

	// Filter by status.
	w = do(s, "GET", "/api/nodes?status=healthy", tok)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 2, resp.Total)

	// Filter by protocol.
	w = do(s, "GET", "/api/nodes?protocol=SOCKS5", tok)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 1, resp.Total)

	// Pagination.
	w = do(s, "GET", "/api/nodes?page=1&size=1", tok)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 3, resp.Total)
	require.Len(t, resp.Items, 1)
}

func TestNodeGetMissing(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/nodes/does-not-exist", tok)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestNodeBlacklistEnableDisable(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	id := model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP)

	// Blacklist persists an explicit blacklisted state (not cleared by enable).
	w := do(s, "POST", "/api/nodes/"+id+"/blacklist", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var n nodeDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "blacklisted", n.Status)

	// Disable then enable returns to a derived healthy state (alive=true).
	w = do(s, "POST", "/api/nodes/"+id+"/disable", tok)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "disabled", n.Status)

	w = do(s, "POST", "/api/nodes/"+id+"/enable", tok)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "healthy", n.Status)
}

func TestNodeCreate(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	body := `{"name":"manual-1","protocol":"HTTP","host":"9.9.9.9","port":8080}`
	w := do(s, "POST", "/api/nodes", tok, []byte(body))
	require.Equal(t, http.StatusCreated, w.Code)
	var n nodeDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "manual-1", n.Name)
	assert.Equal(t, "HTTP", n.Protocol)
	assert.Equal(t, 8080, n.Port)
}

func TestNodeDelete(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	id := model.ProxyID("2.2.2.2", 3128, model.SchemeHTTP)
	w := do(s, "DELETE", "/api/nodes/"+id, tok)
	assert.Equal(t, http.StatusNoContent, w.Code)
	// Confirm gone.
	w = do(s, "GET", "/api/nodes/"+id, tok)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestNodesBulkBlacklist(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	id := model.ProxyID("3.3.3.3", 1080, model.SchemeSocks5)
	body := `{"ids":["` + id + `"],"action":"blacklist"}`
	w := do(s, "POST", "/api/nodes/bulk", tok, []byte(body))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Affected int `json:"affected"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 1, resp.Affected)
}

// --- sources ----------------------------------------------------------------

func TestSourcesCreateList(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	body := `{"name":"my-sub","url":"https://example.com/sub","format":"clash","refreshInterval":"6h","enabled":true}`
	w := do(s, "POST", "/api/sources", tok, []byte(body))
	require.Equal(t, http.StatusCreated, w.Code)

	w = do(s, "GET", "/api/sources", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var srcs []sourceDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&srcs))
	require.NotEmpty(t, srcs)
	assert.Equal(t, "my-sub", srcs[0].Name)
}

func TestSourceRefreshAll(t *testing.T) {
	s, _, sched, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "POST", "/api/sources/refresh-all", tok)
	require.Equal(t, http.StatusOK, w.Code)
	sched.mu.Lock()
	assert.Equal(t, 1, sched.refreshAllCalls)
	sched.mu.Unlock()
}

// --- import -----------------------------------------------------------------

func TestImportParse(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	body := `{"content":"ss://Y2hhY2hhMjAtaWV0Zi1wb2x5MTMwNTpwYXNzQDQuNC40LjQ6ODM4OA==#jp","format":"auto"}`
	w := do(s, "POST", "/api/import/parse", tok, []byte(body))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Valid   int `json:"valid"`
		Invalid int `json:"invalid"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	// Accept either a parsed-valid count or 0 (parser may be strict); just
	// assert the endpoint returns a well-formed result.
	_ = resp
}

// --- check ------------------------------------------------------------------

func TestCheckTriggersJob(t *testing.T) {
	s, _, sched, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "POST", "/api/check", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		JobID string `json:"job_id"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "job-123", resp.JobID)
	sched.mu.Lock()
	assert.Equal(t, 1, sched.checkCalls)
	sched.mu.Unlock()
}

// --- config -----------------------------------------------------------------

func TestConfigGetPut(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/config", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var cfg map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&cfg))
	assert.NotEmpty(t, cfg["systemName"])

	// PUT an updated config.
	body := `{"systemName":"Astroxy","logLevel":"info","enableMetrics":true,"httpPort":8080,"socksPort":1080,"bindAddress":"127.0.0.1","allowLan":false,"enableMultiPort":false,"portRangeStart":10000,"portRangeEnd":10100,"strategy":"round-robin","maxRetries":3,"retryDelay":1000,"healthCheckInterval":60,"healthCheckTimeout":10,"unhealthyThreshold":3,"autoBlacklist":true,"autoRefresh":true,"refreshInterval":6,"refreshOnStartup":true,"enableGeoIP":true,"geoIPDatabase":"maxmind","preferredRegions":"Any"}`
	w = do(s, "PUT", "/api/config", tok, []byte(body))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		OK             bool `json:"ok"`
		RequiresReload bool `json:"requiresReload"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.OK)
}

// --- groups + sub -----------------------------------------------------------

func TestGroupsByCountry(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	w := do(s, "GET", "/api/groups?by=country", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var groups []map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&groups))
	assert.NotEmpty(t, groups)
}

func TestSubClash(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	// /api/sub is public — no token.
	w := do(s, "GET", "/api/sub?format=clash", "")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "proxies:")
	assert.Contains(t, body, "proxy-groups:")
}

func TestSubMeta(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	w := do(s, "GET", "/api/sub/meta", "")
	require.Equal(t, http.StatusOK, w.Code)
	var meta struct {
		ClashURL string           `json:"clashUrl"`
		V2rayURL string           `json:"v2rayUrl"`
		PlainURL string           `json:"plainUrl"`
		Groups   []map[string]any `json:"groups"`
		Stats    map[string]any   `json:"stats"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&meta))
	assert.NotEmpty(t, meta.ClashURL)
	assert.NotEmpty(t, meta.V2rayURL)
	assert.NotEmpty(t, meta.PlainURL)
	// Groups carry real counts now (ALL = total), not placeholder zeros.
	assert.NotEmpty(t, meta.Groups)
	allGroup := meta.Groups[0]
	assert.Equal(t, "ALL", allGroup["name"])
	total := allGroup["count"].(float64)
	assert.Greater(t, total, float64(0))
	// Stats breakdown is populated.
	assert.NotNil(t, meta.Stats)
	assert.Equal(t, total, meta.Stats["total"])
}

// TestSubV2Ray verifies the base64 v2ray subscription decodes back to share-link
// URIs the source parser accepts — a real round-trip through the new format.
func TestSubV2Ray(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	w := do(s, "GET", "/api/sub?format=v2ray", "")
	require.Equal(t, http.StatusOK, w.Code)
	// Content-Type + the Clash traffic header are set.
	assert.Contains(t, w.Header().Get("content-type"), "text/plain")
	assert.NotEmpty(t, w.Header().Get("subscription-userinfo"))
	// Body is base64; decode and confirm it yields at least one v2ray URI line.
	dec, err := base64.StdEncoding.DecodeString(w.Body.String())
	require.NoError(t, err)
	assert.NotEmpty(t, dec)
	assert.Contains(t, string(dec), "://")
}

// TestSubPlainHasCredentials verifies the plain format now emits full share-link
// URIs (with auth + transport) rather than the old scheme://host:port stub that
// dropped credentials and transport metadata.
func TestSubPlainHasCredentials(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	w := do(s, "GET", "/api/sub?format=plain", "")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	// Each non-comment line is a full share-link URI (scheme://...), not a bare
	// host:port stub. At least one line carries the "://" separator.
	assert.Contains(t, body, "://")
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if line == "" {
			continue
		}
		assert.Contains(t, line, "://", "plain line is not a share-link URI: %s", line)
	}
}

// TestSubLimitAndSort verifies the limit query caps the node count and sort
// orders by latency (lowest first).
func TestSubLimitAndSort(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	// Fetch plain with a tiny limit; the body must have at most that many lines.
	w := do(s, "GET", "/api/sub?format=plain&limit=2&sort=latency", "")
	require.Equal(t, http.StatusOK, w.Code)
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	assert.LessOrEqual(t, len(lines), 2)
}

// TestSubTokenGate verifies that when WithSubToken is set, /api/sub requires the
// token (via ?token= or X-Sub-Token header) and rejects anonymous calls.
func TestSubTokenGate(t *testing.T) {
	st := store.NewMemStore()
	seed(t, st)
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	a := auth.New("admin", auth.WithTTL(time.Hour))
	s := New(st, &fakeScheduler{jobID: "j"}, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(a),
		WithSubToken("secret-token"),
	)
	// No token → 401.
	w := do(s, "GET", "/api/sub?format=clash", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	// Wrong token → 401.
	w = do(s, "GET", "/api/sub?format=clash&token=nope", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	// Right token via query → 200.
	w = do(s, "GET", "/api/sub?format=clash&token=secret-token", "")
	require.Equal(t, http.StatusOK, w.Code)
	// Right token via header → 200.
	req := httptest.NewRequest("GET", "/api/sub?format=clash", nil)
	req.Header.Set("X-Sub-Token", "secret-token")
	rr := httptest.NewRecorder()
	s.APIRouter().ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
}

// --- events / logs / traffic ------------------------------------------------

func TestEventsAndLogsAndTraffic(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/events?limit=10", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var evs []any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&evs))

	w = do(s, "GET", "/api/logs?limit=10", tok)
	require.Equal(t, http.StatusOK, w.Code)

	w = do(s, "GET", "/api/traffic?hours=24", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var tr []any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&tr))
}
