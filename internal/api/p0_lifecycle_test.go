package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// --- /api/fetch ---------------------------------------------------------------

// TestFetchTriggersScheduler asserts POST /api/fetch dispatches TriggerFetch on
// the scheduler and returns {ok:true}.
func TestFetchTriggersScheduler(t *testing.T) {
	s, _, sched, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "POST", "/api/fetch", tok)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, true, resp["ok"])
	sched.mu.Lock()
	assert.Equal(t, 1, sched.fetchCalls)
	sched.mu.Unlock()
}

// TestFetchRequiresAuth asserts /api/fetch is behind the auth wall.
func TestFetchRequiresAuth(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "POST", "/api/fetch", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestFetchSchedulerMissing asserts the 503 path when no scheduler is wired.
// newServer always injects a fakeScheduler, so construct a server directly
// with a nil sched to hit the s.sched == nil branch.
func TestFetchSchedulerMissing(t *testing.T) {
	st := store.NewMemStore()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	s := New(st, nil, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(auth.New("admin", auth.WithTTL(time.Hour))),
		WithLogBuffer(logbuf.New(logbuf.DefaultCapacity)),
	)
	tok := loginOK(t, s)
	w := do(s, "POST", "/api/fetch", tok)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "scheduler")
}

// TestFetchSchedulerError asserts the 500 path when TriggerFetch returns an
// error (the s.sched != nil but TriggerFetch fails branch of handleFetch).
func TestFetchSchedulerError(t *testing.T) {
	s, _, sched, _ := newServer(t)
	sched.mu.Lock()
	sched.fetchErr = errors.New("boom")
	sched.mu.Unlock()
	tok := loginOK(t, s)
	w := do(s, "POST", "/api/fetch", tok)
	require.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "boom")
	sched.mu.Lock()
	assert.Equal(t, 1, sched.fetchCalls)
	sched.mu.Unlock()
}

// --- /api/drain ---------------------------------------------------------------

// TestDrainTogglesReadiness asserts POST /api/drain toggles the draining flag
// and /api/health reflects it via ready/draining.
func TestDrainTogglesReadiness(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	// Initially not draining: ready=true.
	hw := do(s, "GET", "/api/health", "")
	require.Equal(t, http.StatusOK, hw.Code)
	var h map[string]any
	require.NoError(t, json.NewDecoder(hw.Body).Decode(&h))
	assert.Equal(t, false, h["draining"])
	assert.Equal(t, true, h["ready"])

	// Drain on.
	w := do(s, "POST", "/api/drain", tok, []byte(`{"drain":true}`))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, true, resp["ok"])
	assert.Equal(t, true, resp["draining"])

	// Health now reports not-ready AND returns 503 so probes/lb/Docker
	// healthcheck stop sending traffic during the drain.
	hw = do(s, "GET", "/api/health", "")
	require.Equal(t, http.StatusServiceUnavailable, hw.Code)
	require.NoError(t, json.NewDecoder(hw.Body).Decode(&h))
	assert.Equal(t, true, h["draining"])
	assert.Equal(t, false, h["ready"])

	// Drain off restores readiness.
	w = do(s, "POST", "/api/drain", tok, []byte(`{"drain":false}`))
	require.Equal(t, http.StatusOK, w.Code)
	hw = do(s, "GET", "/api/health", "")
	require.NoError(t, json.NewDecoder(hw.Body).Decode(&h))
	assert.Equal(t, false, h["draining"])
	assert.Equal(t, true, h["ready"])
}

// TestDrainRequiresAuth asserts /api/drain is behind the auth wall.
func TestDrainRequiresAuth(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "POST", "/api/drain", "", []byte(`{"drain":true}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestDrainBadBody asserts a non-JSON / malformed body yields 400.
func TestDrainBadBody(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "POST", "/api/drain", tok, []byte("not-json"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --- audit middleware ---------------------------------------------------------

// logEntryDTO mirrors logbuf.Entry for JSON unmarshalling in tests.
type logEntryDTO struct {
	ID      int64  `json:"id"`
	Level   string `json:"level"`
	Message string `json:"message"`
	Actor   string `json:"actor"`
	IP      string `json:"ip"`
}

// TestAuditLogRecordsMutating asserts the audit middleware writes an audit
// log entry for a mutating (POST/PUT/DELETE) protected call, with the actor
// set from the session. It uses /api/drain as the mutating endpoint.
func TestAuditLogRecordsMutating(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	_ = do(s, "POST", "/api/drain", tok, []byte(`{"drain":true}`))

	// The audit entry should now be in /api/logs?level=audit.
	w := do(s, "GET", "/api/logs?level=audit&limit=20", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var logs struct {
		Items []logEntryDTO `json:"items"`
		Total int           `json:"total"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&logs))
	require.Greater(t, logs.Total, 0, "expected at least one audit entry")
	var saw bool
	for _, e := range logs.Items {
		if e.Level == "audit" && e.Actor == "admin" && containsStr(e.Message, "/api/drain") {
			saw = true
			break
		}
	}
	assert.True(t, saw, "no audit entry for /api/drain; got %+v", logs.Items)
}

// TestAuditLogSkipsGET asserts GET requests are NOT audited (the middleware
// only records mutating methods). A GET to /api/stats must not produce an
// audit entry.
func TestAuditLogSkipsGET(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	// Perform a GET against a protected route.
	_ = do(s, "GET", "/api/stats", tok)
	// Drain on (mutating) DOES produce an audit entry; use it as the marker.
	_ = do(s, "POST", "/api/drain", tok, []byte(`{"drain":true}`))

	w := do(s, "GET", "/api/logs?level=audit&limit=50", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var logs struct {
		Items []logEntryDTO `json:"items"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&logs))
	// Every audit entry must be a mutating method — none should mention GET.
	for _, e := range logs.Items {
		assert.False(t, containsStr(e.Message, "GET /api/stats"),
			"GET /api/stats was audited (it must not be): %s", e.Message)
	}
}

// containsStr is a tiny strings.Contains helper kept local to avoid a strings
// import solely for two assertions.
func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// --- distribute rate-limit wiring ---------------------------------------------

// TestDistributeRateLimitWiring asserts WithDistributeRateLimit constructs a
// working limiter on the server, and StartDistributeSweeper is a safe no-op
// when no limiter is set. It exercises the public surface main.go uses.
func TestDistributeRateLimitWiring(t *testing.T) {
	s, _, _, _ := newServer(t)
	// newServer does not wire a distribute limiter; start the sweeper and it
	// must be a no-op (not panic) when no limiter is set.
	s.StartDistributeSweeper(make(chan struct{}), time.Hour)
	require.Nil(t, s.distributeLimiter)

	// Construct one via the exported option and confirm it is wired by
	// observing a 429 after draining the burst. Build a fresh server.
	st := store.NewMemStore()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	s2 := New(st, nil, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(auth.New("admin", auth.WithTTL(time.Hour))),
		WithLogBuffer(logbuf.New(logbuf.DefaultCapacity)),
		WithDistributeRateLimit(1.0, 1), // 1 req/s, burst 1
	)
	require.NotNil(t, s2.distributeLimiter)
	// First request within burst passes; second is denied.
	ok1, _ := s2.distributeLimiter.Allow("1.2.3.4")
	assert.True(t, ok1)
	ok2, _ := s2.distributeLimiter.Allow("1.2.3.4")
	assert.False(t, ok2)

	// WithDistributeLimiter (the *ipLimiter variant) wires the exact limiter
	// passed in; cover that option path too.
	lim, _ := newTestLimiter(t, 5.0, 10)
	s3, _, _, _ := newServer(t)
	WithDistributeLimiter(lim)(s3)
	require.Same(t, lim, s3.distributeLimiter)
	// A disabled limiter (rate<=0) is still wired; StartDistributeSweeper calls
	// startSweeper, which must not block. Close the stop channel to terminate.
	s4 := &Server{distributeLimiter: newIPLimiter(0, 10, time.Now)}
	stop := make(chan struct{})
	s4.StartDistributeSweeper(stop, time.Hour)
	close(stop)
}
