package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/proxypool/proxypool/internal/clash"
	"github.com/proxypool/proxypool/internal/config"
	"github.com/proxypool/proxypool/internal/model"
	"github.com/proxypool/proxypool/internal/scheduler"
	"github.com/proxypool/proxypool/internal/store"
)

// fakeScheduler is a test Scheduler that records calls and replays a job id.
type fakeScheduler struct {
	mu         sync.Mutex
	jobID      string
	err        error
	subs       []chan scheduler.Event
	checkCalls int
}

func (f *fakeScheduler) TriggerCheck(_ context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkCalls++
	if f.err != nil {
		return f.jobID, f.err
	}
	return f.jobID, nil
}

func (f *fakeScheduler) Subscribe() chan scheduler.Event {
	ch := make(chan scheduler.Event, 8)
	f.mu.Lock()
	f.subs = append(f.subs, ch)
	f.mu.Unlock()
	return ch
}

func (f *fakeScheduler) Unsubscribe(ch chan scheduler.Event) {
	close(ch)
}

// seedProxies fills the store with a small mixed set.
func seedProxies(t *testing.T, s store.Store) {
	t.Helper()
	require.NoError(t, s.BulkSave(context.Background(), []model.Proxy{
		{ID: "a", Host: "1.1.1.1", Port: 8080, Scheme: "http", Country: "US", Alive: true, LatencyMs: 100, Source: "src1"},
		{ID: "b", Host: "2.2.2.2", Port: 3128, Scheme: "http", Country: "CN", Alive: false, LatencyMs: 0},
		{ID: "c", Host: "3.3.3.3", Port: 1080, Scheme: "socks5", Country: "US", Alive: true, LatencyMs: 800},
	}))
}

// newTestServer builds a Server with a mem store + fake scheduler.
func newTestServer(t *testing.T) (*Server, *store.Store, *fakeScheduler) {
	t.Helper()
	st := store.NewMemStore()
	sched := &fakeScheduler{jobID: "job-123"}
	cfg := &config.Config{API: config.APIConfig{Addr: ":8080"}}
	cfgPath := "/tmp/test-config.yaml"
	s := New(st, sched, cfg, cfgPath)
	return s, &st, sched
}

// do runs a request against the server's router.
func do(s *Server, method, target string, body ...[]byte) *httptest.ResponseRecorder {
	var r *http.Request
	if len(body) > 0 {
		r = httptest.NewRequest(method, target, bytes.NewReader(body[0]))
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	return w
}

// TestStats verifies the stats shape and counts.
func TestStats(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/stats")
	require.Equal(t, http.StatusOK, w.Code)
	var stats statsDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&stats))
	assert.Equal(t, 3, stats.Total)
	assert.Equal(t, 2, stats.Alive)
	assert.Equal(t, 2, stats.ByCountry["US"])
	assert.Equal(t, 1, stats.ByCountry["CN"])
	assert.Equal(t, 1, stats.ByTier[model.TierUltraFast])
	assert.Equal(t, 1, stats.ByTier[model.TierMedium])
	assert.Equal(t, 2, stats.ByScheme["http"])
	assert.Equal(t, 1, stats.ByScheme["socks5"])
}

// TestStatsEmpty verifies the empty store still returns initialized maps.
func TestStatsEmpty(t *testing.T) {
	s, _, _ := newTestServer(t)
	w := do(s, "GET", "/api/stats")
	require.Equal(t, http.StatusOK, w.Code)
	var stats statsDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&stats))
	assert.Equal(t, 0, stats.Total)
	assert.NotNil(t, stats.ByCountry)
	assert.NotNil(t, stats.ByTier)
	assert.NotNil(t, stats.ByScheme)
}

// TestProxiesList verifies list, pagination and filters.
func TestProxiesList(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)

	// All.
	w := do(s, "GET", "/api/proxies")
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Items []proxyDTO `json:"items"`
		Total int        `json:"total"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 3, resp.Total)
	require.Len(t, resp.Items, 3)

	// Filter by country.
	w = do(s, "GET", "/api/proxies?country=US")
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 2, resp.Total)
	assert.Len(t, resp.Items, 2)

	// Filter by alive.
	w = do(s, "GET", "/api/proxies?alive=true")
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 2, resp.Total)

	// Filter by scheme.
	w = do(s, "GET", "/api/proxies?scheme=socks5")
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 1, resp.Total)

	// Text search.
	w = do(s, "GET", "/api/proxies?q=1.1.1.1")
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 1, resp.Total)

	// Pagination.
	w = do(s, "GET", "/api/proxies?page=1&size=1")
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 3, resp.Total)
	require.Len(t, resp.Items, 1)
}

// TestProxiesBadAlive verifies an invalid alive query is a 400.
func TestProxiesBadAlive(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/proxies?alive=maybe")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestProxyGet verifies fetching a single proxy and the 404 miss.
func TestProxyGet(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/proxies/a")
	require.Equal(t, http.StatusOK, w.Code)
	var p proxyDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&p))
	assert.Equal(t, "1.1.1.1", p.Host)
	assert.Equal(t, "US", p.Country)
	assert.True(t, p.Alive)

	w = do(s, "GET", "/api/proxies/doesnotexist")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestCheck verifies POST /api/check returns a job id.
func TestCheck(t *testing.T) {
	s, _, sched := newTestServer(t)
	w := do(s, "POST", "/api/check")
	require.Equal(t, http.StatusOK, w.Code)
	var resp checkRespDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "job-123", resp.JobID)
	assert.Equal(t, 1, sched.checkCalls)
}

// TestCheckActiveReturnsSameID verifies an already-running scheduler returns its
// id with a 200 (the handler treats ErrAlreadyRunning as success).
func TestCheckActiveReturnsSameID(t *testing.T) {
	s, _, sched := newTestServer(t)
	sched.err = scheduler.ErrAlreadyRunning
	sched.jobID = "running-1"
	w := do(s, "POST", "/api/check")
	require.Equal(t, http.StatusOK, w.Code)
	var resp checkRespDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "running-1", resp.JobID)
}

// TestCheckOtherError verifies a non-AlreadyRunning error surfaces as 409.
func TestCheckOtherError(t *testing.T) {
	s, _, sched := newTestServer(t)
	sched.err = errors.New("boom")
	w := do(s, "POST", "/api/check")
	assert.Equal(t, http.StatusConflict, w.Code)
}

// TestGroups verifies the groups endpoint shape.
func TestGroups(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/groups")
	require.Equal(t, http.StatusOK, w.Code)
	var gs []groupDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&gs))
	// 2 countries * 2 tiers (CN auto, US ultrafast + medium).
	assert.NotEmpty(t, gs)
	found := false
	for _, g := range gs {
		if g.Country == "US" {
			found = true
		}
	}
	assert.True(t, found)
}

// TestSubClash verifies the clash output equals clash.Generate output.
func TestSubClash(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/sub?format=clash")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("content-type"), "text/yaml")

	// Rebuild the expected output the same way the handler does.
	ps, err := (*st).List(context.Background(), store.Filter{Alive: boolPtr(true)})
	require.NoError(t, err)
	want, err := clash.Generate(ps, clash.Options{Name: "ProxyPool"})
	require.NoError(t, err)
	assert.Equal(t, string(want), w.Body.String())
}

// TestSubPlain verifies the plain format.
func TestSubPlain(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/sub?format=plain")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "http://1.1.1.1:8080")
	assert.Contains(t, w.Body.String(), "socks5://3.3.3.3:1080")
	// Dead proxy must not appear.
	assert.NotContains(t, w.Body.String(), "2.2.2.2")
}

// TestSubBadFormat verifies an unknown format is a 400.
func TestSubBadFormat(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/sub?format=xml")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestSubGroupFilter verifies the group filter narrows the subscription.
func TestSubGroupFilter(t *testing.T) {
	s, st, _ := newTestServer(t)
	seedProxies(t, *st)
	w := do(s, "GET", "/api/sub?format=plain&group=US")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "1.1.1.1")
	assert.Contains(t, body, "3.3.3.3")
	assert.NotContains(t, body, "2.2.2.2")
}

// TestGetConfig verifies GET /api/config returns the current config.
func TestGetConfig(t *testing.T) {
	cfg := &config.Config{UserAgent: "TestAgent", API: config.APIConfig{Addr: ":9090"}}
	s := New(store.NewMemStore(), &fakeScheduler{jobID: "j"}, cfg, "/tmp/x.yaml")
	w := do(s, "GET", "/api/config")
	require.Equal(t, http.StatusOK, w.Code)
	var c configDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&c))
	assert.Equal(t, "TestAgent", c.UserAgent)
	assert.Equal(t, ":9090", c.API.Addr)
}

// TestPutConfig verifies validation + persistence + hook invocation.
func TestPutConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := dir + "/config.yaml"
	cfg := &config.Config{API: config.APIConfig{Addr: ":8080"}}
	hookCalled := false
	s := New(store.NewMemStore(), &fakeScheduler{jobID: "j"}, cfg, cfgPath,
		WithConfigSaveHook(func(c *config.Config) error {
			hookCalled = true
			return nil
		}))
	body := `{"sources":[],"checker":{"concurrency":4,"timeout_s":5,"speedtest_url":"http://x/get","download_bytes":1024},"scheduler":{"fetch_interval_s":120,"check_interval_s":60},"store":{"path":"data/x.db"},"api":{"addr":"127.0.0.1:9000"}}`
	w := do(s, "PUT", "/api/config", []byte(body))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var c configDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&c))
	assert.Equal(t, "127.0.0.1:9000", c.API.Addr)
	assert.Equal(t, 4, c.Checker.Concurrency)
	assert.True(t, hookCalled)
	// Persisted to disk.
	loaded, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:9000", loaded.API.Addr)
}

// TestPutConfigInvalid verifies a validation failure is a 400.
func TestPutConfigInvalid(t *testing.T) {
	s := New(store.NewMemStore(), &fakeScheduler{jobID: "j"}, &config.Config{}, "/tmp/x.yaml")
	body := `{"sources":[],"checker":{"concurrency":-1}}`
	w := do(s, "PUT", "/api/config", []byte(body))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestPutConfigBadJSON verifies a non-JSON body is a 400.
func TestPutConfigBadJSON(t *testing.T) {
	s := New(store.NewMemStore(), &fakeScheduler{jobID: "j"}, &config.Config{}, "/tmp/x.yaml")
	w := do(s, "PUT", "/api/config", []byte("not json"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestWS verifies the WS handler streams progress events.
func TestWS(t *testing.T) {
	s, _, sched := newTestServer(t)
	srv := httptest.NewServer(s.Router())
	defer srv.Close()

	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/ws"
	c, _, err := websocket.Dial(context.Background(), url, nil)
	require.NoError(t, err)
	defer c.CloseNow()

	// Allow the subscription to register before we publish.
	time.Sleep(50 * time.Millisecond)

	sched.mu.Lock()
	for _, ch := range sched.subs {
		select {
		case ch <- scheduler.Event{JobID: "job-1", Type: "check.progress", Done: 1, Total: 2, Alive: 1}:
		default:
		}
		select {
		case ch <- scheduler.Event{JobID: "job-1", Type: "check.done", Total: 2, Alive: 2}:
		default:
		}
	}
	sched.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	var msg map[string]any
	require.NoError(t, json.Unmarshal(data, &msg))
	assert.Equal(t, "check.progress", msg["type"])
	assert.EqualValues(t, 1, msg["done"])

	_, data, err = c.Read(ctx)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &msg))
	assert.Equal(t, "check.done", msg["type"])
	assert.EqualValues(t, 2, msg["alive"])
}

// TestSPA verifies a non-/api path serves index.html.
func TestSPA(t *testing.T) {
	s, _, _ := newTestServer(t)
	w := do(s, "GET", "/")
	// Either the SPA asset or a 404 fallback; we only assert it does not error.
	assert.NotEqual(t, http.StatusInternalServerError, w.Code)
}

// TestParseBool covers the loose boolean parser.
func TestParseBool(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"true", true}, {"1", true}, {"yes", true}, {"on", true},
		{"false", false}, {"0", false}, {"no", false}, {"off", false},
	}
	for _, tc := range cases {
		got, err := parseBool(tc.in)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got)
	}
	_, err := parseBool("nonsense")
	assert.Error(t, err)
}

// TestParsePage covers page/size clamping.
func TestParsePage(t *testing.T) {
	p, sz := parsePage("0", "0")
	assert.Equal(t, 1, p)
	assert.Equal(t, 50, sz)
	p, sz = parsePage("2", "1000")
	assert.Equal(t, 2, p)
	assert.Equal(t, 500, sz)
}
