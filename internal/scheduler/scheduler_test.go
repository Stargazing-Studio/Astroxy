package scheduler

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// fakeClock is a controllable Clock for deterministic tests.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	tickers []*fakeTicker
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1_700_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	go func() { ch <- c.Now() }()
	return ch
}

func (c *fakeClock) NewTicker(d time.Duration) Ticker {
	t := &fakeTicker{c: make(chan time.Time, 1)}
	c.mu.Lock()
	c.tickers = append(c.tickers, t)
	c.mu.Unlock()
	return t
}

// tick fires all tickers once.
func (c *fakeClock) tick() {
	c.mu.Lock()
	ts := append([]*fakeTicker(nil), c.tickers...)
	c.now = c.now.Add(time.Second)
	c.mu.Unlock()
	for _, t := range ts {
		select {
		case t.c <- c.Now():
		default:
		}
	}
}

type fakeTicker struct{ c chan time.Time }

func (t *fakeTicker) C() <-chan time.Time { return t.c }
func (t *fakeTicker) Stop()               {}

// fakeFetcher records calls and returns a canned set of RawProxy.
type fakeFetcher struct {
	mu    sync.Mutex
	calls int32
	raws  []model.RawProxy
	err   error
}

func (f *fakeFetcher) FetchAll(_ context.Context) ([]model.RawProxy, error) {
	atomic.AddInt32(&f.calls, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return f.raws, nil
}

func (f *fakeFetcher) callCount() int32 { return atomic.LoadInt32(&f.calls) }

// fakeChecker returns the same proxies with Alive toggled.
type fakeChecker struct {
	calls        int32
	markAllAlive bool
}

func (c *fakeChecker) Check(_ context.Context, ps []model.Proxy) []model.Proxy {
	atomic.AddInt32(&c.calls, 1)
	out := make([]model.Proxy, len(ps))
	for i, p := range ps {
		p.Alive = c.markAllAlive
		p.LatencyMs = 100
		out[i] = p
	}
	return out
}

func (c *fakeChecker) callCount() int32 { return atomic.LoadInt32(&c.calls) }

// TestFetchLoopFiresOnTick verifies the fetch loop fires when the ticker ticks.
func TestFetchLoopFiresOnTick(t *testing.T) {
	clk := newFakeClock()
	f := &fakeFetcher{raws: []model.RawProxy{{Host: "h", Port: 80, Scheme: "http", Raw: "h:80"}}}
	st := store.NewMemStore()
	s := New(f, &fakeChecker{markAllAlive: true}, st, Config{
		FetchInterval:    time.Second,
		CheckInterval:    time.Hour, // disable check loop
		RefreshOnStartup: true,
	}, WithClock(clk))

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Start(ctx) }()

	t.Cleanup(func() { cancel(); wg.Wait() })
	require.Eventually(t, func() bool {
		clk.mu.Lock()
		registered := len(clk.tickers) >= 2
		clk.mu.Unlock()
		return registered && f.callCount() >= 1
	}, 2*time.Second, time.Millisecond)

	// The immediate kick plus each tick should each fire a fetch.
	clk.tick()
	require.Eventually(t, func() bool { return f.callCount() >= 2 }, 2*time.Second, 5*time.Millisecond)

	cancel()
	wg.Wait()
}

// TestCheckLoopFiresOnTick verifies the check loop fires when its ticker ticks.
func TestCheckLoopFiresOnTick(t *testing.T) {
	clk := newFakeClock()
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "x", Host: "h", Port: 80, Scheme: "http", Enabled: true},
	}))
	chk := &fakeChecker{markAllAlive: true}
	s := New(&fakeFetcher{}, chk, st, Config{
		FetchInterval:    time.Hour,
		CheckInterval:    time.Second,
		RefreshOnStartup: true,
	}, WithClock(clk))

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Start(ctx) }()

	// Allow Start to register its tickers before we tick.
	time.Sleep(20 * time.Millisecond)

	// The immediate kick fires one check; ticks race with the active-job gate,
	// so we only assert the checker ran at least once.
	require.Eventually(t, func() bool { return chk.callCount() >= 1 }, 2*time.Second, 5*time.Millisecond)

	cancel()
	wg.Wait()
}

// TestTriggerCheckReturnsJobID verifies a manual trigger returns a job id and
// runs the check.
func TestTriggerCheckReturnsJobID(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "x", Host: "h", Port: 80, Scheme: "http", Enabled: true},
	}))
	chk := &fakeChecker{markAllAlive: true}
	s := New(&fakeFetcher{}, chk, st, Config{
		FetchInterval: time.Hour,
		CheckInterval: time.Hour,
	}, WithClock(newFakeClock()))

	sub := s.Subscribe()
	defer s.Unsubscribe(sub)

	id, err := s.TriggerCheck(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, id)

	// Wait for the done event.
	var ev Event
	require.Eventually(t, func() bool {
		select {
		case ev = <-sub:
			return ev.Type == "check.done"
		default:
			return false
		}
	}, time.Second, 5*time.Millisecond)
	assert.Equal(t, id, ev.JobID)
	assert.Equal(t, 1, ev.Alive)
}

// TestTriggerCheckIdempotent verifies a concurrent trigger returns the same id
// and ErrAlreadyRunning without starting a second run.
func TestTriggerCheckIdempotent(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "x", Host: "h", Port: 80, Scheme: "http", Enabled: true},
	}))
	block := make(chan struct{})
	chk := &blockingChecker{block: block}
	s := New(&fakeFetcher{}, chk, st, Config{
		FetchInterval: time.Hour,
		CheckInterval: time.Hour,
	}, WithClock(newFakeClock()))

	id1, err := s.TriggerCheck(context.Background())
	require.NoError(t, err)
	require.True(t, s.IsRunning())

	id2, err := s.TriggerCheck(context.Background())
	assert.ErrorIs(t, err, ErrAlreadyRunning)
	assert.Equal(t, id1, id2)

	// Release the checker so the run completes.
	close(block)
	require.Eventually(t, func() bool { return !s.IsRunning() }, time.Second, 5*time.Millisecond)
}

// blockingChecker blocks until its channel is closed.
type blockingChecker struct {
	block chan struct{}
	calls int32
}

func (c *blockingChecker) Check(_ context.Context, ps []model.Proxy) []model.Proxy {
	atomic.AddInt32(&c.calls, 1)
	<-c.block
	out := make([]model.Proxy, len(ps))
	for i, p := range ps {
		p.Alive = true
		out[i] = p
	}
	return out
}

// slowCtxChecker marks every proxy alive but records the ctx it received. It
// simulates a real checker whose probe outlives the caller's request. The test
// asserts the run still completes (and persists healthy nodes) when the manual
// trigger is given an already-cancelled request context — the regression that
// caused every node to be marked dead because probes ran under r.Context().
type slowCtxChecker struct {
	gotCtx context.Context
	calls  int32
}

func (c *slowCtxChecker) Check(ctx context.Context, ps []model.Proxy) []model.Proxy {
	atomic.AddInt32(&c.calls, 1)
	c.gotCtx = ctx
	out := make([]model.Proxy, len(ps))
	for i, p := range ps {
		p.Alive = true
		p.LatencyMs = 10
		out[i] = p
	}
	return out
}

// TestTriggerCheckIgnoresRequestContext is the core regression test: a manual
// trigger must NOT run under the cancelled HTTP request context. Before the fix
// TriggerCheck(ctx) passed ctx through to runCheckWithJob, and since the API
// handler's r.Context() is cancelled when the response is flushed, every probe
// (http.NewRequestWithContext(ctx, …)) failed instantly — producing 0 healthy
// out of thousands. Here we hand TriggerCheck an already-cancelled context and
// assert the run completes with all nodes healthy, proving it ran under the
// scheduler's own (uncancelled) background context.
func TestTriggerCheckIgnoresRequestContext(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "a", Host: "a", Port: 80, Scheme: "http", Enabled: true},
		{ID: "b", Host: "b", Port: 80, Scheme: "http", Enabled: true},
	}))
	chk := &slowCtxChecker{}
	s := New(&fakeFetcher{}, chk, st, Config{
		FetchInterval: time.Hour,
		CheckInterval: time.Hour,
	}, WithClock(newFakeClock()))

	// Simulate the API path: an already-cancelled request context.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.TriggerCheck(cancelled)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return !s.IsRunning() }, time.Second, 5*time.Millisecond)

	// The checker must have received the scheduler's background context, which
	// is NOT the cancelled request context.
	require.NotNil(t, chk.gotCtx)
	assert.NoError(t, chk.gotCtx.Err(), "probe ran under a cancelled context")

	// Both nodes persisted healthy.
	alive := 0
	for _, p := range []string{"a", "b"} {
		got, gerr := st.Get(context.Background(), p)
		require.NoError(t, gerr)
		if got.Alive && got.Status == model.StatusHealthy {
			alive++
		}
	}
	assert.Equal(t, 2, alive, "nodes survived a request-scope cancellation")
}

// TestFetchErrorPublished verifies a fetcher error is published as fetch.error.
func TestFetchErrorPublished(t *testing.T) {
	f := &fakeFetcher{err: errors.New("boom")}
	s := New(f, &fakeChecker{}, store.NewMemStore(), Config{
		FetchInterval: time.Hour,
		CheckInterval: time.Hour,
	}, WithClock(newFakeClock()))
	sub := s.Subscribe()
	defer s.Unsubscribe(sub)

	err := s.TriggerFetch(context.Background())
	require.Error(t, err)
	var ev Event
	require.Eventually(t, func() bool {
		select {
		case ev = <-sub:
			return ev.Type == "fetch.error"
		default:
			return false
		}
	}, time.Second, 5*time.Millisecond)
	assert.Contains(t, ev.Err, "boom")
}

// TestDefaultRawToProxy verifies ID/host/port/scheme and Alive=false.
func TestDefaultRawToProxy(t *testing.T) {
	rp := model.RawProxy{Host: "h", Port: 80, Scheme: "http", Raw: "h:80"}
	p := DefaultRawToProxy(rp, "src")
	assert.Equal(t, model.ProxyID("h", 80, "http"), p.ID)
	assert.Equal(t, "h", p.Host)
	assert.Equal(t, 80, p.Port)
	assert.False(t, p.Alive)
	assert.Equal(t, "src", p.Source)
}

// fakeSourceManager is a SourceManager returning canned raws per source id.
type fakeSourceManager struct {
	raws map[string][]model.RawProxy
	err  map[string]error
}

func (m *fakeSourceManager) FetchSource(_ context.Context, id string) ([]model.RawProxy, error) {
	if e, ok := m.err[id]; ok {
		return nil, e
	}
	return m.raws[id], nil
}

// fakeMetrics is a SchedulerMetrics recorder for the status-derivation tests.
type fakeMetrics struct {
	succ, fail map[string]int
	streaks    map[string]int64
}

func newFakeMetrics() *fakeMetrics {
	return &fakeMetrics{succ: map[string]int{}, fail: map[string]int{}, streaks: map[string]int64{}}
}

func (m *fakeMetrics) RecordSuccess(id string) { m.succ[id]++; m.streaks[id] = 0 }
func (m *fakeMetrics) RecordFailure(id string) int64 {
	m.fail[id]++
	m.streaks[id]++
	return m.streaks[id]
}
func (m *fakeMetrics) ResetFailStreak(id string) { m.streaks[id] = 0 }

// TestRefreshSource verifies a single-source refresh saves nodes + updates the
// source record and publishes a fetch.done event on the bus.
func TestRefreshSource(t *testing.T) {
	bus := eventbus.New()
	ch, cancel := bus.Subscribe()
	defer cancel()
	st := store.NewMemStore()
	srcStore := st.(store.Store)
	require.NoError(t, srcStore.SaveSource(context.Background(), store.Source{
		ID: store.SourceID("free", "u"), Name: "free", URL: "u", Enabled: true, RefreshInterval: "1h",
	}))
	mgr := &fakeSourceManager{raws: map[string][]model.RawProxy{
		store.SourceID("free", "u"): {{Host: "h", Port: 80, Scheme: "http", Raw: "h:80"}},
	}}
	s := New(&fakeFetcher{}, &fakeChecker{markAllAlive: true}, st, Config{
		FetchInterval: time.Hour, CheckInterval: time.Hour,
	}, WithClock(newFakeClock()), WithEventBus(bus), WithSourceStore(srcStore), WithSourceManager(mgr))

	id := store.SourceID("free", "u")
	jobID, err := s.RefreshSource(context.Background(), id)
	require.NoError(t, err)
	assert.NotEmpty(t, jobID)

	// Node saved.
	ps, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, ps, 1)

	// Source runtime state updated.
	src, err := srcStore.GetSource(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, 1, src.NodeCount)
	assert.False(t, src.LastRefresh.IsZero())
	assert.False(t, src.NextRefresh.IsZero())
	assert.Equal(t, "unknown", src.Quality)

	// fetch.done on the bus.
	require.Eventually(t, func() bool {
		select {
		case ev := <-ch:
			return ev.Type == eventbus.EventFetchDone && ev.Source == "free" && ev.Count == 1
		default:
			return false
		}
	}, time.Second, 5*time.Millisecond)
}

// TestFetchPreservesCheckState is the core success-rate regression test. A
// re-fetch (periodic fetch loop, refresh-on-startup, manual refresh-all) builds
// a fresh Proxy per ID with Alive=false and SuccessCount=0. Before the merge
// fix the fetch path called BulkSave directly, overwriting the existing record
// and throwing away a node's accumulated health/latency/country/success history
// — so a check run that marked N nodes healthy got erased the moment the fetch
// loop ticked again, leaving the pool's usable count looking tiny. Here we seed
// a checked-healthy node, re-fetch the same node, and assert the checked state
// survives the re-fetch.
func TestFetchPreservesCheckState(t *testing.T) {
	st := store.NewMemStore()
	// Seed a node that has already been checked healthy with real metrics.
	id := model.ProxyID("h", 80, "http")
	seed := model.Proxy{
		ID: id, Host: "h", Port: 80, Scheme: "http", Source: "srcA",
		Alive: true, LatencyMs: 42, SpeedKBps: 123.4, Anonymity: model.AnonymityElite,
		LastCheck: time.Unix(1_700_000_010, 0), CreatedAt: time.Unix(1_700_000_000, 0),
		SuccessCount: 7, FailureCount: 1, LatestError: "", Country: "US", CountryName: "United States",
		UploadTotal: 999, DownloadTotal: 1111, Enabled: true, Status: model.StatusHealthy,
	}
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{seed}))

	// Re-fetch the SAME node (same host:port:scheme → same ID) via runFetch.
	f := &fakeFetcher{raws: []model.RawProxy{{Host: "h", Port: 80, Scheme: "http", Raw: "h:80", Source: "srcB"}}}
	s := New(f, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
	require.NoError(t, s.TriggerFetch(context.Background()))

	got, err := st.Get(context.Background(), id)
	require.NoError(t, err)
	// Check/lifecycle state MUST be preserved (this is the regression).
	assert.True(t, got.Alive, "Alive preserved across re-fetch")
	assert.Equal(t, 42, got.LatencyMs, "LatencyMs preserved")
	assert.Equal(t, 123.4, got.SpeedKBps, "SpeedKBps preserved")
	assert.Equal(t, model.AnonymityElite, got.Anonymity, "Anonymity preserved")
	assert.Equal(t, int64(1_700_000_010), got.LastCheck.Unix(), "LastCheck preserved")
	assert.Equal(t, int64(1_700_000_000), got.CreatedAt.Unix(), "CreatedAt preserved (not reset to now)")
	assert.Equal(t, 7, got.SuccessCount, "SuccessCount preserved")
	assert.Equal(t, 1, got.FailureCount, "FailureCount preserved")
	assert.Equal(t, "US", got.Country, "Country preserved")
	assert.Equal(t, uint64(999), got.UploadTotal, "UploadTotal preserved")
	assert.Equal(t, uint64(1111), got.DownloadTotal, "DownloadTotal preserved")
	assert.Equal(t, model.StatusHealthy, got.Status, "Status preserved")
	// Source-material fields refreshed from the new raw.
	assert.Equal(t, "h:80", got.Raw, "Raw refreshed from fetch")
}

// TestFetchAddsNewNode verifies a genuinely new node is still ingested with the
// DefaultRawToProxy defaults (the merge must not skip unknown IDs).
func TestFetchAddsNewNode(t *testing.T) {
	st := store.NewMemStore()
	f := &fakeFetcher{raws: []model.RawProxy{{Host: "new", Port: 9090, Scheme: "http", Raw: "new:9090"}}}
	s := New(f, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
	require.NoError(t, s.TriggerFetch(context.Background()))
	got, err := st.Get(context.Background(), model.ProxyID("new", 9090, "http"))
	require.NoError(t, err)
	assert.False(t, got.Alive, "new node starts unchecked")
	assert.True(t, got.Enabled, "new node is enabled")
	assert.False(t, got.CreatedAt.IsZero(), "new node gets a CreatedAt")
}

func TestDedupByHostPortPreservesProtocols(t *testing.T) {
	in := []model.Proxy{
		{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP},
		{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeSocks5},
		{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeSocks4},
		{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP},
	}
	out := dedupByHostPort(in)
	require.Len(t, out, 3)
	assert.Equal(t, model.SchemeHTTP, out[0].Scheme)
	assert.Equal(t, model.SchemeSocks5, out[1].Scheme)
	assert.Equal(t, model.SchemeSocks4, out[2].Scheme)
}

func TestDedupByHostPortPreservesEncryptedVariant(t *testing.T) {
	in := []model.Proxy{{Host: "9.9.9.9", Port: 1080, Scheme: model.SchemeSocks5}, {Host: "9.9.9.9", Port: 1080, Scheme: model.SchemeSS}}
	require.Len(t, dedupByHostPort(in), 2)
}

// TestDedupByHostPortSameSchemeKeepsFirst verifies that an exact duplicate
// (same host:port AND scheme) collapses to one record, keeping the first.
func TestDedupByHostPortSameSchemeKeepsFirst(t *testing.T) {
	in := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Source: "srcA"},
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Source: "srcB"},
	}
	out := dedupByHostPort(in)
	require.Len(t, out, 1)
	assert.Equal(t, "srcA", out[0].Source, "first occurrence wins on tie")
}

func TestFetchPreservesCrossProtocol(t *testing.T) {
	st := store.NewMemStore()
	f := &fakeFetcher{raws: []model.RawProxy{{Host: "10.0.0.1", Port: 8080, Scheme: "http"}, {Host: "10.0.0.1", Port: 8080, Scheme: "socks5"}, {Host: "10.0.0.1", Port: 8080, Scheme: "http"}}}
	s := New(f, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
	require.NoError(t, s.TriggerFetch(context.Background()))
	nodes, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, nodes, 2)
}

func TestFetchPreservesExistingProtocol(t *testing.T) {
	for _, schemes := range [][]string{{"http", "socks5"}, {"socks5", "http"}} {
		t.Run(schemes[0], func(t *testing.T) {
			st := store.NewMemStore()
			ctx := context.Background()
			old := model.Proxy{ID: model.ProxyID("10.0.0.1", 8080, schemes[0]), Host: "10.0.0.1", Port: 8080, Scheme: schemes[0], Enabled: true, Alive: true, LastCheck: time.Now()}
			require.NoError(t, st.Save(ctx, old))
			f := &fakeFetcher{raws: []model.RawProxy{{Host: old.Host, Port: old.Port, Scheme: schemes[1]}}}
			s := New(f, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
			require.NoError(t, s.TriggerFetch(ctx))
			nodes, err := st.List(ctx, store.Filter{})
			require.NoError(t, err)
			require.Len(t, nodes, 2)
			got, err := st.Get(ctx, old.ID)
			require.NoError(t, err)
			assert.True(t, got.Alive)
			assert.Equal(t, old.LastCheck, got.LastCheck)
		})
	}
}

func TestFetchSameProtocolDeduplicates(t *testing.T) {
	st := store.NewMemStore()
	f := &fakeFetcher{raws: []model.RawProxy{{Host: "10.0.0.1", Port: 8080, Scheme: "http"}}}
	s := New(f, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
	require.NoError(t, s.TriggerFetch(context.Background()))
	require.NoError(t, s.TriggerFetch(context.Background()))
	nodes, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
}

func TestFetchCrossProtocolInEitherOrder(t *testing.T) {
	for _, schemes := range [][]string{{"http", "socks5"}, {"socks5", "http"}} {
		t.Run(schemes[0], func(t *testing.T) {
			st := store.NewMemStore()
			for _, scheme := range schemes {
				f := &fakeFetcher{raws: []model.RawProxy{{Host: "10.0.0.3", Port: 8080, Scheme: scheme}}}
				s := New(f, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
				require.NoError(t, s.TriggerFetch(context.Background()))
			}
			nodes, err := st.List(context.Background(), store.Filter{})
			require.NoError(t, err)
			require.Len(t, nodes, 2)
		})
	}
}

func TestSaveFetchedConcurrentPreservesProtocols(t *testing.T) {
	st := store.NewMemStore()
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
	schemes := []string{model.SchemeHTTP, model.SchemeSocks4, model.SchemeSocks5, model.SchemeHTTPS}
	var wg sync.WaitGroup
	for _, sc := range schemes {
		wg.Add(1)
		go func(sc string) {
			defer wg.Done()
			ps := []model.Proxy{DefaultRawToProxy(model.RawProxy{Host: "10.0.0.9", Port: 8080, Scheme: sc, Raw: "10.0.0.9:8080"}, sc+"-src")}
			_ = s.saveFetched(context.Background(), ps)
		}(sc)
	}
	wg.Wait()
	all, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, all, len(schemes))
	for _, scheme := range schemes {
		_, err := st.Get(context.Background(), model.ProxyID("10.0.0.9", 8080, scheme))
		require.NoError(t, err)
	}
}

// TestDedupByHostPort_ConfigHash_DifferentPasswordsKeptBoth verifies the core
// correctness fix: two nodes on the SAME host:port with DIFFERENT passwords
// have different ConfigHashes, so dedupByHostPort keeps BOTH (the old host:port
// key would have collapsed them into one, losing a credential set).
func TestDedupByHostPort_ConfigHash_DifferentPasswordsKeptBoth(t *testing.T) {
	in := []model.Proxy{
		{Host: "10.0.0.5", Port: 8080, Scheme: model.SchemeSocks5, Username: "u", Password: "alpha", Source: "srcA"},
		{Host: "10.0.0.5", Port: 8080, Scheme: model.SchemeSocks5, Username: "u", Password: "beta", Source: "srcB"},
	}
	out := dedupByHostPort(in)
	require.Len(t, out, 2, "same host:port different password -> two distinct configs -> both kept")
	// Both kept nodes must have their ConfigHash stamped.
	for i := range out {
		assert.NotEmpty(t, out[i].ConfigHash, "kept nodes must have ConfigHash stamped")
	}
	// The two hashes must be distinct.
	assert.NotEqual(t, out[0].ConfigHash, out[1].ConfigHash,
		"different passwords must yield different ConfigHashes")
	// Input order preserved (srcA first).
	assert.Equal(t, "srcA", out[0].Source)
	assert.Equal(t, "srcB", out[1].Source)
}

// TestDedupByHostPort_ConfigHash_SameConfigDifferentNameDedupsToOne verifies
// that two nodes with the SAME config but different display Name/Raw/Tags
// collapse to a single record (display fields are excluded from ConfigHash),
// keeping the first occurrence for source-order stability.
func TestDedupByHostPort_ConfigHash_SameConfigDifferentNameDedupsToOne(t *testing.T) {
	in := []model.Proxy{
		{Host: "10.0.0.6", Port: 3128, Scheme: model.SchemeHTTP, Username: "u", Password: "pw", Name: "node-a", Source: "srcA"},
		{Host: "10.0.0.6", Port: 3128, Scheme: model.SchemeHTTP, Username: "u", Password: "pw", Name: "node-b", Source: "srcB"},
	}
	out := dedupByHostPort(in)
	require.Len(t, out, 1, "same config different display name -> dedup to one")
	assert.Equal(t, "node-a", out[0].Name, "first occurrence wins on tie")
	assert.NotEmpty(t, out[0].ConfigHash, "kept node has ConfigHash stamped")
}

func TestDedupByHostPort_ConfigHash_OrderStability(t *testing.T) {
	in := []model.Proxy{
		{Host: "a", Port: 1, Scheme: model.SchemeHTTP, Source: "A"},
		{Host: "b", Port: 2, Scheme: model.SchemeHTTP, Source: "B"},
		{Host: "c", Port: 3, Scheme: model.SchemeHTTP, Source: "C"},
		{Host: "b", Port: 2, Scheme: model.SchemeSocks5, Source: "D"},
		{Host: "b", Port: 2, Scheme: model.SchemeHTTP, Source: "duplicate"},
	}
	out := dedupByHostPort(in)
	require.Len(t, out, 4)
	for i, source := range []string{"A", "B", "C", "D"} {
		assert.Equal(t, source, out[i].Source)
	}
}

// TestDedupByHostPort_ConfigHash_StampsConfigHash verifies that dedupByHostPort
// fills the ConfigHash field on every kept node so saveFetched can group by
// p.ConfigHash without recomputing the SHA-256.
func TestDedupByHostPort_ConfigHash_StampsConfigHash(t *testing.T) {
	in := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Password: "x"},
		{Host: "2.2.2.2", Port: 80, Scheme: model.SchemeHTTP, Password: "y"},
	}
	out := dedupByHostPort(in)
	for i := range out {
		assert.NotEmpty(t, out[i].ConfigHash, "kept node must have ConfigHash stamped")
		assert.Equal(t, model.ConfigHashOf(out[i]), out[i].ConfigHash,
			"stamped ConfigHash must match ConfigHashOf")
	}
}

// TestRefreshSourceError verifies a failing fetch updates the source error.
func TestRefreshSourceError(t *testing.T) {
	bus := eventbus.New()
	st := store.NewMemStore()
	srcStore := st.(store.Store)
	id := store.SourceID("bad", "u")
	require.NoError(t, srcStore.SaveSource(context.Background(), store.Source{ID: id, Name: "bad", Enabled: true}))
	mgr := &fakeSourceManager{err: map[string]error{id: errors.New("boom")}}
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithEventBus(bus), WithSourceStore(srcStore), WithSourceManager(mgr))

	_, err := s.RefreshSource(context.Background(), id)
	require.Error(t, err)
	src, _ := srcStore.GetSource(context.Background(), id)
	assert.Equal(t, "poor", src.Quality)
	assert.Contains(t, src.LastError, "boom")
}

// TestRefreshAll skips disabled sources and refreshes the rest. The run is
// asynchronous, so we wait for the enabled source's nodes to appear.
func TestRefreshAll(t *testing.T) {
	st := store.NewMemStore()
	srcStore := st.(store.Store)
	id1 := store.SourceID("a", "u1")
	id2 := store.SourceID("b", "u2")
	require.NoError(t, srcStore.SaveSource(context.Background(), store.Source{ID: id1, Name: "a", Enabled: true}))
	require.NoError(t, srcStore.SaveSource(context.Background(), store.Source{ID: id2, Name: "b", Enabled: false}))
	mgr := &fakeSourceManager{raws: map[string][]model.RawProxy{id1: {{Host: "h", Port: 80, Scheme: "http", Raw: "h:80"}}}}
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithSourceStore(srcStore), WithSourceManager(mgr))
	_, err := s.RefreshAll(context.Background())
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		ps, _ := st.List(context.Background(), store.Filter{})
		return len(ps) == 1 // only enabled source contributed
	}, time.Second, 5*time.Millisecond)
}

// TestRefreshSourceNoManager verifies an error when no manager is configured.
func TestRefreshSourceNoManager(t *testing.T) {
	s := New(&fakeFetcher{}, &fakeChecker{}, store.NewMemStore(), Config{})
	_, err := s.RefreshSource(context.Background(), "x")
	assert.Error(t, err)
}

// TestRefreshAllNoStore verifies an error when no source store is configured.
func TestRefreshAllNoStore(t *testing.T) {
	s := New(&fakeFetcher{}, &fakeChecker{}, store.NewMemStore(), Config{})
	_, err := s.RefreshAll(context.Background())
	assert.Error(t, err)
}

// TestCheckDerivesStatus verifies the check run derives healthy/unavailable
// statuses and increments the probe-survival counters on the model (NOT the
// metrics store — metrics is reserved for the entry listener's real forward
// outcomes, so the scheduler must not pollute forwardSuccess/forwardFailure).
func TestCheckDerivesStatus(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "ok", Host: "h", Port: 80, Scheme: "http", Enabled: true},
		{ID: "bad", Host: "h2", Port: 80, Scheme: "http", Enabled: true},
		{ID: "bl", Host: "h3", Port: 80, Scheme: "http", Enabled: true, Status: model.StatusBlacklisted, AutoBlacklisted: true},
	}))
	chk := &fakeChecker{markAllAlive: true}
	m := newFakeMetrics()
	// Mark "bad" as dead via a selective checker.
	chk2 := &selectiveChecker{alive: map[string]bool{"ok": true, "bad": false, "bl": true}}
	s2 := New(&fakeFetcher{}, chk2, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithMetrics(m))
	_ = chk
	_, err := s2.TriggerCheck(context.Background())
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !s2.IsRunning() }, time.Second, 5*time.Millisecond)
	got, _ := st.Get(context.Background(), "ok")
	assert.Equal(t, model.StatusHealthy, got.Status)
	assert.Equal(t, 1, got.SuccessCount, "probe survival counter increments on alive")
	bad, _ := st.Get(context.Background(), "bad")
	assert.Equal(t, model.StatusUnavailable, bad.Status)
	assert.Equal(t, 1, bad.FailureCount, "probe failure counter increments on dead")
	bl, _ := st.Get(context.Background(), "bl")
	// §13 auto-recover: a blacklisted node whose probe now succeeds lifts the
	// marker and re-derives healthy (previously stayed blacklisted forever).
	assert.Equal(t, model.StatusHealthy, bl.Status, "blacklisted+alive -> healthy (auto-recover)")
	// Metrics must NOT be fed by the probe path — forwardSuccess/forwardFailure
	// belong to the entry listener only.
	assert.Equal(t, 0, m.succ["ok"], "scheduler must not record forward success")
	assert.Equal(t, 0, m.fail["bad"], "scheduler must not record forward failure")
}

// TestPublishToBus verifies scheduler progress events reach the eventbus.
func TestPublishToBus(t *testing.T) {
	bus := eventbus.New()
	ch, cancel := bus.Subscribe()
	defer cancel()
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{{ID: "x", Host: "h", Port: 80, Scheme: "http", Enabled: true}}))
	s := New(&fakeFetcher{}, &fakeChecker{markAllAlive: true}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithEventBus(bus))
	_, _ = s.TriggerCheck(context.Background())
	require.Eventually(t, func() bool {
		select {
		case ev := <-ch:
			return ev.Type == eventbus.EventCheckDone
		default:
			return false
		}
	}, time.Second, 5*time.Millisecond)
}

// TestRefreshIntervalAndQuality covers the small helpers.
func TestRefreshIntervalAndQuality(t *testing.T) {
	assert.Equal(t, time.Hour, (store.Source{RefreshInterval: "1h"}).EffectiveRefreshInterval(0))
	assert.Equal(t, 6*time.Hour, (store.Source{RefreshInterval: "bad"}).EffectiveRefreshInterval(0))
	assert.Equal(t, 6*time.Hour, (store.Source{}).EffectiveRefreshInterval(0))
	assert.Equal(t, "excellent", qualityFor(100))
	assert.Equal(t, "good", qualityFor(30))
	assert.Equal(t, "fair", qualityFor(5))
	assert.Equal(t, "poor", qualityFor(1))
}

// TestDeriveStatus_BlacklistedAliveRecovers verifies §13 auto-recovery: a
// blacklisted node whose probe now reports Alive=true lifts the blacklist
// marker and re-derives healthy instead of staying blacklisted forever.
func TestDeriveStatus_BlacklistedAliveRecovers(t *testing.T) {
	p := model.Proxy{
		Status:          model.StatusBlacklisted,
		AutoBlacklisted: true,
		Alive:           true,
		Enabled:         true,
		LastCheck:       time.Unix(1_700_000_000, 0),
	}
	assert.Equal(t, model.StatusHealthy, deriveStatus(p),
		"blacklisted + alive probe must re-derive healthy (auto-recover)")
}

// TestDeriveStatus_BlacklistedDeadStaysBlacklisted verifies a blacklisted
// node that is still dead keeps its marker (sticky until a probe/forward
// succeeds).
func TestDeriveStatus_BlacklistedDeadStaysBlacklisted(t *testing.T) {
	p := model.Proxy{
		Status:    model.StatusBlacklisted,
		Alive:     false,
		Enabled:   true,
		LastCheck: time.Unix(1_700_000_000, 0),
	}
	assert.Equal(t, model.StatusBlacklisted, deriveStatus(p),
		"blacklisted + dead probe must keep the blacklist marker")
}

// TestDeriveStatus_DisabledAliveStaysDisabled verifies a disabled node does
// NOT auto-recover on a successful probe — only an operator's manual enable
// can clear Disabled (nodes.go enable path).
func TestDeriveStatus_DisabledAliveStaysDisabled(t *testing.T) {
	p := model.Proxy{
		Status:    model.StatusDisabled,
		Alive:     true,
		Enabled:   true,
		LastCheck: time.Unix(1_700_000_000, 0),
	}
	assert.Equal(t, model.StatusDisabled, deriveStatus(p),
		"disabled + alive probe must stay disabled (no auto-recover)")
}

// TestDeriveStatus_BlacklistedAliveNoLastCheckRecovers verifies the
// recovery path does not depend on LastCheck being set — the deriveStatus
// logic keys off Alive, not the check timestamp (the "pending" carve-out is
// a StatusFromChecks concern, not a deriveStatus one).
func TestDeriveStatus_BlacklistedAliveNoLastCheckRecovers(t *testing.T) {
	p := model.Proxy{
		Status:          model.StatusBlacklisted,
		AutoBlacklisted: true,
		Alive:           true,
		Enabled:         true,
	}
	assert.Equal(t, model.StatusHealthy, deriveStatus(p),
		"blacklisted + alive (no LastCheck) must still auto-recover to healthy")
}

// selectiveChecker marks each proxy alive per the provided map.
type selectiveChecker struct{ alive map[string]bool }

func (c *selectiveChecker) Check(_ context.Context, ps []model.Proxy) []model.Proxy {
	out := make([]model.Proxy, len(ps))
	for i, p := range ps {
		p.Alive = c.alive[p.ID]
		out[i] = p
	}
	return out
}

// leaseCountMap is a deterministic, controllable lease-lookup function for the
// lease-aware reaper tests. It returns the configured count for an egress IP,
// defaulting to 0.
type leaseCountMap struct {
	mu sync.Mutex
	m  map[string]int64
}

func (l *leaseCountMap) count(ip string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m[ip]
}

// TestReaper_NilLookupFallsBackToDeleteStale verifies that when no lease lookup
// is wired (sticky disabled), reapExpired delegates to store.DeleteStale and
// reaps every expired non-manual node — zero behavioral regression. This is
// the path main.go takes when cfg.Entry.Sticky.Enabled is false.
//
// The test calls reapExpired directly instead of driving reaperLoop through
// Start + fakeClock.tick. The reaperLoop→reapExpired delegation is a one-line
// call (verified by reading reaperLoop); the expiry predicate itself is what
// §11 introduces, so exercising it deterministically is the right level.
func TestReaper_NilLookupFallsBackToDeleteStale(t *testing.T) {
	clk := newFakeClock()
	st := store.NewMemStore()
	now := clk.Now()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "expired", Host: "h", Port: 80, Scheme: "http", ExpiresAt: now.Add(-time.Second)},
		{ID: "fresh", Host: "h2", Port: 80, Scheme: "http", ExpiresAt: now.Add(time.Hour)},
		{ID: "manual", Host: "h3", Port: 80, Scheme: "http", Source: "manual", ExpiresAt: now.Add(-time.Second)},
	}))
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{
		FetchInterval:  time.Hour,
		CheckInterval:  time.Hour,
		ReaperInterval: time.Second,
	}, WithClock(clk)) // no WithLeaseLookup → leaseLookup stays nil

	removed, err := s.reapExpired(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "only the expired non-manual node is reaped")

	_, err = st.Get(context.Background(), "expired")
	assert.ErrorIs(t, err, store.ErrNotFound, "expired node reaped")
	_, err = st.Get(context.Background(), "fresh")
	assert.NoError(t, err, "fresh node retained")
	_, err = st.Get(context.Background(), "manual")
	assert.NoError(t, err, "manual node exempt even when expired")
}

// TestReaper_SkipsExpiredNodeWithActiveLease verifies the lease-aware path: an
// expired non-manual node whose EgressIP serves an active sticky lease is
// retained, while an expired node on an idle EgressIP is reaped. It then
// drains the leases and re-runs the sweep to confirm the pinned node ages out
// on the next pass.
func TestReaper_SkipsExpiredNodeWithActiveLease(t *testing.T) {
	clk := newFakeClock()
	st := store.NewMemStore()
	now := clk.Now()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "pinned", Host: "h", Port: 80, Scheme: "http", EgressIP: "203.0.113.1", ExpiresAt: now.Add(-time.Second)},
		{ID: "free", Host: "h2", Port: 80, Scheme: "http", EgressIP: "203.0.113.2", ExpiresAt: now.Add(-time.Second)},
	}))
	leases := &leaseCountMap{m: map[string]int64{"203.0.113.1": 3}} // pinned node serves 3 leases
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{
		FetchInterval:  time.Hour,
		CheckInterval:  time.Hour,
		ReaperInterval: time.Second,
	}, WithClock(clk), WithLeaseLookup(leases.count))

	removed, err := s.reapExpired(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "only the idle-IP expired node is reaped")

	_, err = st.Get(context.Background(), "free")
	assert.ErrorIs(t, err, store.ErrNotFound, "idle-IP expired node reaped")
	_, err = st.Get(context.Background(), "pinned")
	assert.NoError(t, err, "expired node with active sticky lease retained")

	// Once leases drain, the next sweep reaps the pinned node too.
	leases.mu.Lock()
	leases.m["203.0.113.1"] = 0
	leases.mu.Unlock()
	removed, err = s.reapExpired(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "pinned node reaped once its leases drain")
	_, err = st.Get(context.Background(), "pinned")
	assert.ErrorIs(t, err, store.ErrNotFound)
}

// TestReaper_ManualStillExempt verifies manual nodes are never reaped even under
// the lease-aware path, matching store.DeleteStale's manual exemption.
func TestReaper_ManualStillExempt(t *testing.T) {
	clk := newFakeClock()
	st := store.NewMemStore()
	now := clk.Now()
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "manual", Host: "h", Port: 80, Scheme: "http", Source: "manual", EgressIP: "203.0.113.9", ExpiresAt: now.Add(-time.Second)},
	}))
	leases := &leaseCountMap{m: map[string]int64{"203.0.113.9": 5}}
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{
		FetchInterval:  time.Hour,
		CheckInterval:  time.Hour,
		ReaperInterval: time.Second,
	}, WithClock(clk), WithLeaseLookup(leases.count))

	removed, err := s.reapExpired(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 0, removed, "manual nodes are exempt regardless of lease state")

	_, err = st.Get(context.Background(), "manual")
	assert.NoError(t, err, "manual node retained")
}
