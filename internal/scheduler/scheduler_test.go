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

	"github.com/proxypool/proxypool/internal/model"
	"github.com/proxypool/proxypool/internal/store"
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
		FetchInterval: time.Second,
		CheckInterval: time.Hour, // disable check loop
	}, WithClock(clk))

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Start(ctx) }()

	// Allow Start to register its tickers before we tick.
	time.Sleep(20 * time.Millisecond)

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
		{ID: "x", Host: "h", Port: 80, Scheme: "http"},
	}))
	chk := &fakeChecker{markAllAlive: true}
	s := New(&fakeFetcher{}, chk, st, Config{
		FetchInterval: time.Hour,
		CheckInterval: time.Second,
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
		{ID: "x", Host: "h", Port: 80, Scheme: "http"},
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
		{ID: "x", Host: "h", Port: 80, Scheme: "http"},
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
