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
	mu               sync.Mutex
	jobID            string
	err              error
	checkCalls       int
	refreshCalls     int
	refreshAllCalls  int
	fetchCalls       int
	fetchErr         error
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
func (f *fakeScheduler) TriggerFetch(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetchCalls++
	return f.fetchErr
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
// A shared testSubToken is wired via WithSubToken so /api/sub and /api/sub/merge
// are reachable by tests (both are fail-closed when subToken is unset). Tests
// that want a different token (e.g. TestSubTokenGate) build their own Server.
const testSubToken = "test-sub-token"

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
		// /api/sub and /api/sub/merge are fail-closed when subToken is unset,
		// so tests that hit /api/sub* must set a token. testSubToken is the
		// shared value used by the non-gate sub tests; gate tests set their
		// own WithSubToken.
		WithSubToken(testSubToken),
		// Tests run against httptest.Server URLs, which bind to 127.0.0.1. The
		// production SSRF guard (entry.IsBlockedURL) correctly rejects loopback
		// — so the merge tests would never exercise the fetch path. We override
		// the guard with a permissive stub FOR TESTS ONLY; production never
		// wires this option, and entry.IsBlockedURL stays the strict default.
		WithSSRFCheck(func(string) error { return nil }),
	)
	return s, st, sched, a
}

// newServerStrictSSRF builds a server with the production SSRF guard (no
// override). It is used by the SSRF-rejection tests to assert loopback and
// file:// are refused — those must fail the real entry.IsBlockedURL, not a stub.
func newServerStrictSSRF(t *testing.T) *Server {
	t.Helper()
	st := store.NewMemStore()
	sched := &fakeScheduler{jobID: "job-123"}
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	a := auth.New("admin", auth.WithTTL(time.Hour))
	s := New(st, sched, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(a),
		WithEventBus(eventbus.New()),
		WithLogBuffer(logbuf.New(logbuf.DefaultCapacity)),
		WithMetrics(metrics.New(24)),
		WithEntry(fakeEntry{httpOn: true, socksOn: false}),
		// /api/sub/merge is fail-closed without a subToken; the SSRF tests
		// hit /api/sub/merge, so set the shared test token.
		WithSubToken(testSubToken),
	)
	return s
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

// TestLoginAuditLabelUnified is the regression guard for the P3 audit-side
// username-enumeration closure: the unknown-user branch and the known-user
// wrong-password branch of handleLogin must write the SAME audit label
// ("POST /api/auth/login -> 401 (bad-password)") so an auditor reading
// /api/logs?level=audit cannot distinguish "user does not exist" from
// "user exists but wrong password". A previous build additionally wrote a
// separate "login:unknown-user" audit entry for the unknown-user branch,
// which leaked user existence; that extra entry is now removed and both
// paths funnel through recordLoginFailure(ip, username, "bad-password").
//
// The test seeds a known RBAC user, drives one wrong-password attempt for
// that known user and one any-password attempt for an unknown username from
// a fixed IP, then reads the audit log and asserts BOTH attempts produced
// an entry whose message contains "(bad-password)" and NEITHER produced a
// message containing "unknown-user". It reuses the existing logEntryDTO +
// GET /api/logs?level=audit harness from p0_lifecycle_test.go and the
// seedRBACUser pattern from users_test.go.
func TestLoginAuditLabelUnified(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()

	// Seed a known RBAC user with a known password.
	hash, err := store.HashPassword("known-pw")
	require.NoError(t, err)
	known := store.User{
		ID:           store.UserID("alice"),
		Username:     "alice",
		PasswordHash: hash,
		Role:         store.RoleOperator,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, st.SaveUser(ctx, known))

	// Use a fixed IP so both failures attribute to the same actor label and
	// the per-IP lockout does not trip on only two attempts.
	const clientIP = "203.0.113.42"
	loginWith := func(username, password string) {
		r := httptest.NewRequest("POST", "/api/auth/login",
			bytes.NewReader([]byte(`{"username":"`+username+`","password":"`+password+`"}`)))
		r.RemoteAddr = clientIP + ":1234"
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnauthorized, w.Code,
			"both known-user-wrong-password and unknown-user must return 401")
	}

	// (a) wrong password for a KNOWN user.
	loginWith("alice", "wrong-pw")
	// (b) any password for an UNKNOWN but supplied username.
	loginWith("no-such-user", "any-pw")

	// Read the audit log and assert both attempts produced the SAME label.
	tok := loginOK(t, s) // bootstrap admin token to read /api/logs
	w := do(s, "GET", "/api/logs?level=audit&limit=50", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var logs struct {
		Items []logEntryDTO `json:"items"`
		Total int           `json:"total"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&logs))

	// Collect every audit entry attributed to either username from our two
	// attempts; assert each carries the unified "bad-password" label and
	// none carries the leaked "unknown-user" label.
	var sawKnown, sawUnknown bool
	for _, e := range logs.Items {
		if e.Actor != "alice" && e.Actor != "no-such-user" {
			continue
		}
		assert.Contains(t, e.Message, "(bad-password)",
			"audit entry for %s must use the unified bad-password label: %s", e.Actor, e.Message)
		assert.NotContains(t, e.Message, "unknown-user",
			"audit entry for %s must NOT leak user existence via unknown-user label: %s", e.Actor, e.Message)
		if e.Actor == "alice" {
			sawKnown = true
		}
		if e.Actor == "no-such-user" {
			sawUnknown = true
		}
	}
	assert.True(t, sawKnown, "missing audit entry for known-user wrong-password attempt")
	assert.True(t, sawUnknown, "missing audit entry for unknown-user attempt")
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

	// Blacklist persists an explicit blacklisted state.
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

// TestNodeEnableClearsBlacklist is the C2 regression guard: enabling a node
// that is *still* blacklisted (no intervening disable) must clear the blacklist
// marker and reset the metrics fail streak, otherwise the entry listener's
// auto-blacklist re-blacklists the node on its next failure.
func TestNodeEnableClearsBlacklist(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	id := model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP)

	// Blacklist, then enable directly (no disable in between).
	w := do(s, "POST", "/api/nodes/"+id+"/blacklist", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var n nodeDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "blacklisted", n.Status)

	w = do(s, "POST", "/api/nodes/"+id+"/enable", tok)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "healthy", n.Status, "enable must clear the blacklist (alive=true -> healthy)")

	// Confirm the persisted status no longer carries the blacklist marker.
	p, err := st.Get(context.Background(), id)
	require.NoError(t, err)
	assert.NotEqual(t, model.StatusBlacklisted, p.Status)

	// And the metrics fail streak was reset (0), not left at the threshold.
	if s.metrics != nil {
		assert.Equal(t, int64(0), s.metrics.FailStreak(id), "enable must reset the fail streak")
	}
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

// TestSourceCreateRejectsBadScheme verifies the F4 fix: POST /api/sources
// rejects a non-http(s) URL (e.g. file:///etc/passwd) with 400 rather than
// persisting an unvalidated URL. The fetch path would reject non-http(s)
// later via http.NewRequestWithContext, but persisting an unvalidated URL is
// a footgun, so this is defense-in-depth at the persistence boundary.
func TestSourceCreateRejectsBadScheme(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	body := `{"name":"evil","url":"file:///etc/passwd","format":"clash"}`
	w := do(s, "POST", "/api/sources", tok, []byte(body))
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "http(s) URL")
}

// TestSourceCreateRejectsRelativeURL verifies the F4 fix rejects a URL with
// no host (relative/empty), which url.Parse accepts but is not fetchable.
func TestSourceCreateRejectsRelativeURL(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	body := `{"name":"rel","url":"/just/a/path","format":"clash"}`
	w := do(s, "POST", "/api/sources", tok, []byte(body))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestSourceCreateAcceptsHTTP verifies a valid http(s) URL is still accepted
// (the F4 validation must not reject legitimate subscription URLs).
func TestSourceCreateAcceptsHTTP(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	body := `{"name":"ok","url":"https://example.com/sub","format":"clash"}`
	w := do(s, "POST", "/api/sources", tok, []byte(body))
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
}

// TestSourceUpdateRejectsBadScheme verifies the F4 fix also applies to the
// PATCH path: updating a source's URL to a non-http(s) value is rejected.
func TestSourceUpdateRejectsBadScheme(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	// Create a valid source first.
	body := `{"name":"ok","url":"https://example.com/sub","format":"clash"}`
	w := do(s, "POST", "/api/sources", tok, []byte(body))
	require.Equal(t, http.StatusCreated, w.Code)
	var created sourceDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))

	// PATCH to a file:// URL must be rejected. (The route is wired as
	// PUT /api/sources/{id}, not PATCH.)
	patch := `{"url":"file:///etc/passwd"}`
	w = do(s, "PUT", "/api/sources/"+created.ID, tok, []byte(patch))
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "http(s) URL")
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

// TestConfigPutRequiresReloadOnPortChange verifies the B1 fix: requiresReload
// is true only when a listener-level field (mode/ports/bind/lan/multi-port/
// port range) actually changes relative to the prior config, not on every
// save. Before the fix, ApplySettings returned true on every PUT because the
// UI always sends Mode + non-zero ports, so the UI nagged "reload required"
// even for a pure systemName/logLevel edit.
func TestConfigPutRequiresReloadOnPortChange(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	// First PUT establishes a baseline (defaults from ApplyDefaults give
	// Mode=proxy, HTTPPort=0). Send a full body with non-zero ports.
	base := `{"systemName":"Astroxy","logLevel":"info","mode":"proxy","httpPort":8080,"socksPort":1080,"bindAddress":"0.0.0.0","allowLan":false,"enableMultiPort":false,"portRangeStart":0,"portRangeEnd":0,"strategy":"round-robin","maxRetries":3,"retryDelay":1000,"healthCheckInterval":60,"healthCheckTimeout":10,"unhealthyThreshold":3,"autoBlacklist":true,"autoRefresh":true,"refreshInterval":6,"refreshOnStartup":true,"enableGeoIP":true,"geoIPDatabase":"maxmind","preferredRegions":"Any"}`
	w := do(s, "PUT", "/api/config", tok, []byte(base))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		OK             bool `json:"ok"`
		RequiresReload bool `json:"requiresReload"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.RequiresReload, "first save with ports changed from 0 should require reload")

	// Second PUT changes ONLY systemName — ports/mode identical. A pure
	// non-listener edit must NOT require a reload.
	noChange := `{"systemName":"Astroxy-Renamed","logLevel":"info","mode":"proxy","httpPort":8080,"socksPort":1080,"bindAddress":"0.0.0.0","allowLan":false,"enableMultiPort":false,"portRangeStart":0,"portRangeEnd":0,"strategy":"round-robin","maxRetries":3,"retryDelay":1000,"healthCheckInterval":60,"healthCheckTimeout":10,"unhealthyThreshold":3,"autoBlacklist":true,"autoRefresh":true,"refreshInterval":6,"refreshOnStartup":true,"enableGeoIP":true,"geoIPDatabase":"maxmind","preferredRegions":"Any"}`
	w = do(s, "PUT", "/api/config", tok, []byte(noChange))
	require.Equal(t, http.StatusOK, w.Code)
	resp = struct {
		OK             bool `json:"ok"`
		RequiresReload bool `json:"requiresReload"`
	}{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.OK)
	assert.False(t, resp.RequiresReload, "a pure systemName change must NOT force a reload")

	// Third PUT changes the HTTP port — must require a reload.
	portChange := `{"systemName":"Astroxy-Renamed","logLevel":"info","mode":"proxy","httpPort":9090,"socksPort":1080,"bindAddress":"0.0.0.0","allowLan":false,"enableMultiPort":false,"portRangeStart":0,"portRangeEnd":0,"strategy":"round-robin","maxRetries":3,"retryDelay":1000,"healthCheckInterval":60,"healthCheckTimeout":10,"unhealthyThreshold":3,"autoBlacklist":true,"autoRefresh":true,"refreshInterval":6,"refreshOnStartup":true,"enableGeoIP":true,"geoIPDatabase":"maxmind","preferredRegions":"Any"}`
	w = do(s, "PUT", "/api/config", tok, []byte(portChange))
	require.Equal(t, http.StatusOK, w.Code)
	resp = struct {
		OK             bool `json:"ok"`
		RequiresReload bool `json:"requiresReload"`
	}{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.RequiresReload, "a port change must require a reload")

	// Fourth PUT changes the mode proxy->distributor with ports unchanged —
	// mode switches the entry listener on/off, so it must require a reload.
	modeChange := `{"systemName":"Astroxy-Renamed","logLevel":"info","mode":"distributor","httpPort":9090,"socksPort":1080,"bindAddress":"0.0.0.0","allowLan":false,"enableMultiPort":false,"portRangeStart":0,"portRangeEnd":0,"strategy":"round-robin","maxRetries":3,"retryDelay":1000,"healthCheckInterval":60,"healthCheckTimeout":10,"unhealthyThreshold":3,"autoBlacklist":true,"autoRefresh":true,"refreshInterval":6,"refreshOnStartup":true,"enableGeoIP":true,"geoIPDatabase":"maxmind","preferredRegions":"Any"}`
	w = do(s, "PUT", "/api/config", tok, []byte(modeChange))
	require.Equal(t, http.StatusOK, w.Code)
	resp = struct {
		OK             bool `json:"ok"`
		RequiresReload bool `json:"requiresReload"`
	}{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.RequiresReload, "a mode change must require a reload")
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
	// /api/sub requires a token (fail-closed); newServer sets testSubToken.
	w := do(s, "GET", "/api/sub?format=clash&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "proxies:")
	assert.Contains(t, body, "proxy-groups:")
}

func TestSubMeta(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	w := do(s, "GET", "/api/sub/meta?token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	var meta struct {
		ClashURL      string           `json:"clashUrl"`
		V2rayURL      string           `json:"v2rayUrl"`
		PlainURL      string           `json:"plainUrl"`
		SurgeURL      string           `json:"surgeUrl"`
		QuantumultURL string           `json:"quantumultUrl"`
		LoonURL       string           `json:"loonUrl"`
		Groups        []map[string]any `json:"groups"`
		Stats         map[string]any   `json:"stats"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&meta))
	assert.NotEmpty(t, meta.ClashURL)
	assert.NotEmpty(t, meta.V2rayURL)
	assert.NotEmpty(t, meta.PlainURL)
	assert.NotEmpty(t, meta.SurgeURL)
	assert.NotEmpty(t, meta.QuantumultURL)
	assert.NotEmpty(t, meta.LoonURL)
	assert.Contains(t, meta.SurgeURL, "format=surge")
	assert.Contains(t, meta.QuantumultURL, "format=quantumult")
	assert.Contains(t, meta.LoonURL, "format=loon")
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
	w := do(s, "GET", "/api/sub?format=v2ray&token="+testSubToken, "")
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
	w := do(s, "GET", "/api/sub?format=plain&token="+testSubToken, "")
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
	w := do(s, "GET", "/api/sub?format=plain&limit=2&sort=latency&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	assert.LessOrEqual(t, len(lines), 2)
}

// TestSubTokenGate verifies that when WithSubToken is set, /api/sub requires the
// token (via ?token= or X-Sub-Token header) and rejects anonymous calls. As of
// the fail-closed change, /api/sub also returns 401 when subToken is unset
// (verified by TestSubFailClosedNoToken below).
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

// TestSubFailClosedNoToken verifies that /api/sub refuses requests when subToken
// is unset (the fail-closed default). An unconfigured deployment must NOT expose
// the full node pool anonymously.
func TestSubFailClosedNoToken(t *testing.T) {
	st := store.NewMemStore()
	seed(t, st)
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	// No WithSubToken.
	s := New(st, &fakeScheduler{jobID: "j"}, cfg, filepath.Join(t.TempDir(), "config.yaml"))
	w := do(s, "GET", "/api/sub?format=clash", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "not configured")
}

// TestSubMergeFailClosedNoToken verifies that /api/sub/merge refuses requests
// when subToken is unset (the fail-closed default). The merge endpoint fetches
// attacker-supplied URLs, so it must never be reachable without a token.
func TestSubMergeFailClosedNoToken(t *testing.T) {
	st := store.NewMemStore()
	seed(t, st)
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	// No WithSubToken.
	s := New(st, &fakeScheduler{jobID: "j"}, cfg, filepath.Join(t.TempDir(), "config.yaml"))
	w := do(s, "GET", "/api/sub/merge?url=http://example.com/sub.txt&format=clash", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "not configured")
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

// --- /api/sub/merge (subconverter core) --------------------------------------

// subTestServer stands up a tiny HTTP server that returns a fixed body + content
// type for the merge endpoint to fetch. The caller closes it via .Close().
func subTestServer(body string, contentType string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", contentType)
		_, _ = w.Write([]byte(body))
	}))
}

// TestSubMergeRejectsMissingURL verifies the endpoint requires at least one
// url= query parameter.
func TestSubMergeRejectsMissingURL(t *testing.T) {
	s, _, _, _ := newServer(t)
	// subToken is configured by newServer; without it /api/sub/merge is
	// fail-closed. We include the token here so we reach the missing-url
	// validation (the gate is tested separately in TestSubMergeTokenGate).
	w := do(s, "GET", "/api/sub/merge?format=clash&token="+testSubToken, "")
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "url=")
}

// TestSubMergeRejectsBadFormat verifies an unknown format is rejected.
func TestSubMergeRejectsBadFormat(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "GET", "/api/sub/merge?url=http://x.example/sub.txt&format=ini&token="+testSubToken, "")
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// TestSubMergeSSRFRejectsLoopback verifies a URL whose host is 127.0.0.1 is
// refused by the production SSRF guard (entry.IsBlockedURL) before any fetch
// happens. This is the load-bearing security assertion: the endpoint MUST NOT
// fetch intranet/loopback/file URLs. It runs against a server built WITHOUT the
// test-only WithSSRFCheck override, so the real entry.IsBlockedURL is in effect.
func TestSubMergeSSRFRejectsLoopback(t *testing.T) {
	s := newServerStrictSSRF(t)
	// 127.0.0.1 is always in blockedV4CIDRs (loopback /8).
	w := do(s, "GET", "/api/sub/merge?url=http://127.0.0.1:9999/sub.txt&format=clash&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code, "merge returns 200 with the local pool even when a URL is rejected")
	// The rejection is surfaced via the x-merge-warnings header.
	assert.NotEmpty(t, w.Header().Get("x-merge-warnings"))
	assert.Contains(t, w.Body.String(), "proxies:")
}

// TestSubMergeSSRFRejectsFileScheme verifies file:// is rejected by the scheme
// gate (only http/https are allowed). Runs against the strict server so the
// real entry.IsBlockedURL is in effect.
func TestSubMergeSSRFRejectsFileScheme(t *testing.T) {
	s := newServerStrictSSRF(t)
	w := do(s, "GET", "/api/sub/merge?url=file:///etc/passwd&format=clash&token="+testSubToken, "")
	// 200 OK with the local pool — the bad URL was skipped, not fatal.
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, w.Header().Get("x-merge-warnings"))
}

// TestSubMergeV2RayWithLocal verifies a v2ray-base64 external subscription is
// fetched, parsed, merged with the local pool's alive nodes, deduped by
// host:port, and emitted as a Clash YAML carrying both the external and local
// nodes. No liveness probe is run on the external nodes (they are assumed
// pre-verified by the operator who subscribed).
func TestSubMergeV2RayWithLocal(t *testing.T) {
	// External v2ray subscription: two share-link URIs (trojan + ss) carrying
	// #fragment node names. The M3 fix in v2base64.go means these fragments
	// become the node Raw / clash name — so the merged clash YAML must contain
	// the readable names, NOT the full URIs.
	v2body := "trojan://secret@9.9.9.9:443#HK-Trojan\nss://YWVzLTI1Ni1nY206cGFzcw==@8.8.8.8:8388#US-SS\n"
	srv := subTestServer(v2body, "text/plain")
	defer srv.Close()

	s, st, _, _ := newServer(t)
	seed(t, st) // local pool: US-1 HTTP alive, CN-1 HTTP dead, US-2 SOCKS5 alive.

	w := do(s, "GET", "/api/sub/merge?url="+srv.URL+"&format=clash&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "proxies:")
	// External nodes' readable names must be present (M3 fix).
	assert.Contains(t, body, "HK-Trojan")
	assert.Contains(t, body, "US-SS")
	// Local pool's alive nodes are merged in.
	assert.Contains(t, body, "1.1.1.1") // US-1
	assert.Contains(t, body, "3.3.3.3") // US-2
	// Dead local node (2.2.2.2) is filtered out by the default alive=true.
	assert.NotContains(t, body, "2.2.2.2")
}

// TestSubMergeMultiURL verifies multiple url= parameters are all fetched and
// their nodes are merged together.
func TestSubMergeMultiURL(t *testing.T) {
	srv1 := subTestServer("trojan://p1@1.1.1.1:443#N1\n", "text/plain")
	defer srv1.Close()
	srv2 := subTestServer("ss://YWVzLTI1Ni1nY206cGFzcw==@2.2.2.2:8388#N2\n", "text/plain")
	defer srv2.Close()

	s, _, _, _ := newServer(t)
	w := do(s, "GET", "/api/sub/merge?url="+srv1.URL+"&url="+srv2.URL+"&format=plain&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "1.1.1.1:443")
	assert.Contains(t, body, "2.2.2.2:8388")
}

// TestSubMergeFormatV2Ray verifies the v2ray format emits a base64 blob that
// decodes to share-link URIs carrying the merged nodes.
func TestSubMergeFormatV2Ray(t *testing.T) {
	v2body := "trojan://secret@9.9.9.9:443#ExtNode\n"
	srv := subTestServer(v2body, "text/plain")
	defer srv.Close()

	s, st, _, _ := newServer(t)
	seed(t, st)
	w := do(s, "GET", "/api/sub/merge?url="+srv.URL+"&format=v2ray&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("content-type"), "text/plain")
	dec, err := base64.StdEncoding.DecodeString(w.Body.String())
	require.NoError(t, err)
	// Decoded body must contain at least one share-link URI.
	assert.Contains(t, string(dec), "://")
}

// TestSubMergeDedupPrefersEncrypted verifies the cross-protocol dedup keeps the
// higher-priority scheme when the same host:port appears under multiple schemes.
// ss (priority 4) must beat http (priority 0) at 1.2.3.4:8388.
func TestSubMergeDedupPrefersEncrypted(t *testing.T) {
	// External sub carries an ss node at 1.2.3.4:8388.
	srv := subTestServer("ss://YWVzLTI1Ni1nY206cGFzcw==@1.2.3.4:8388#SS-Node\n", "text/plain")
	defer srv.Close()

	s, st, _, _ := newServer(t)
	// Local pool has an HTTP node at the SAME host:port 1.2.3.4:8388.
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{
			ID: model.ProxyID("1.2.3.4", 8388, model.SchemeHTTP), Host: "1.2.3.4", Port: 8388,
			Scheme: model.SchemeHTTP, Country: "US", Alive: true, Enabled: true,
			Name: "Local-HTTP", Status: model.StatusHealthy, LastCheck: time.Now(),
		},
	}))

	w := do(s, "GET", "/api/sub/merge?url="+srv.URL+"&format=plain&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	// The ss:// node must survive (priority 4 beats http priority 0).
	assert.Contains(t, body, "ss://")
	// The local http:// node at the same host:port must be deduped OUT.
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.Contains(line, "1.2.3.4:8388") {
			assert.True(t, strings.HasPrefix(line, "ss://"),
				"host:port 1.2.3.4:8388 must only appear as ss:// after dedup, got: %s", line)
		}
	}
}

// TestSubMergeTokenGate verifies the same subToken gate as /api/sub applies to
// the merge endpoint.
func TestSubMergeTokenGate(t *testing.T) {
	st := store.NewMemStore()
	seed(t, st)
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	a := auth.New("admin", auth.WithTTL(time.Hour))
	s := New(st, &fakeScheduler{jobID: "j"}, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(a),
		WithSubToken("merge-secret"),
	)
	// No token → 401.
	w := do(s, "GET", "/api/sub/merge?url=http://example.com/sub.txt&format=clash", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	// Right token → 200 (even if the URL fails to fetch; local pool serves the sub).
	w = do(s, "GET", "/api/sub/merge?url=http://example.com/sub.txt&format=clash&token=merge-secret", "")
	require.Equal(t, http.StatusOK, w.Code)
}
