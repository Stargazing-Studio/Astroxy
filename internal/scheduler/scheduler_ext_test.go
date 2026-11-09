package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// --- Test doubles ------------------------------------------------------------

// fakeProgressChecker implements both Checker and the optional
// progressChecker interface so runCheckWithJob takes the streaming path.
// It splits ps into batches of batchSize and invokes progress per batch.
type fakeProgressChecker struct {
	calls      int32
	markAlive  bool
	batchSize  int
	gotCtx     context.Context
	gotBatchSz int
}

func (c *fakeProgressChecker) Check(ctx context.Context, ps []model.Proxy) []model.Proxy {
	return c.CheckWithProgress(ctx, ps, nil)
}

func (c *fakeProgressChecker) CheckWithProgress(ctx context.Context, ps []model.Proxy, progress checker.Progress, batchSize ...int) []model.Proxy {
	atomic.AddInt32(&c.calls, 1)
	c.gotCtx = ctx
	if len(batchSize) > 0 {
		c.gotBatchSz = batchSize[0]
	}
	out := make([]model.Proxy, len(ps))
	copy(out, ps)
	bs := c.batchSize
	if bs <= 0 {
		bs = 50
	}
	for i := range out {
		out[i].Alive = c.markAlive
		out[i].LatencyMs = 100
	}
	if progress == nil {
		return out
	}
	for i := 0; i < len(out); i += bs {
		end := i + bs
		if end > len(out) {
			end = len(out)
		}
		if err := progress(out[i:end]); err != nil {
			return out[:end]
		}
	}
	return out
}

func (c *fakeProgressChecker) callCount() int32 { return atomic.LoadInt32(&c.calls) }

// errorBulkStore wraps a mem store and fails BulkSave after N successful
// calls, returning the canned error. Used to exercise the streaming BulkSave
// failure path (B4).
type errorBulkStore struct {
	store.Store
	mu        sync.Mutex
	failAfter int
	calls     int
	err       error
}

func newErrorBulkStore(failAfter int, err error) *errorBulkStore {
	return &errorBulkStore{Store: store.NewMemStore(), failAfter: failAfter, err: err}
}

func (s *errorBulkStore) BulkSave(ctx context.Context, ps []model.Proxy) error {
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()
	if n > s.failAfter {
		return s.err
	}
	return s.Store.BulkSave(ctx, ps)
}

func (s *errorBulkStore) CallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// --- Item 34: streaming BulkSave failure surfaces in check.done (B4 fix) ------

// TestRunCheckStreamingBulkSaveFails is the B4 regression: when BulkSave fails
// mid-run, the terminal check.done event MUST carry the error (instead of
// looking successful) and runCheckWithJob MUST return it. Before the fix the
// streaming path discarded CheckWithProgress's return and published an
// unconditionally-successful check.done, so the frontend reported "check
// complete" while only the pre-failure batches persisted.
func TestRunCheckStreamingBulkSaveFails(t *testing.T) {
	// 10 nodes, batchSize 5 → 2 batches. The second BulkSave fails.
	st := newErrorBulkStore(1, errors.New("disk full"))
	require.NoError(t, st.Store.BulkSave(context.Background(), nodes(10)))
	chk := &fakeProgressChecker{markAlive: true, batchSize: 5}
	s := New(&fakeFetcher{}, chk, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
	sub := s.Subscribe()
	defer s.Unsubscribe(sub)

	id, err := s.TriggerCheck(context.Background())
	require.NoError(t, err)
	_ = id

	// The run must complete (activeJob cleared).
	require.Eventually(t, func() bool { return !s.IsRunning() }, time.Second, 5*time.Millisecond)

	// Drain events: find the terminal check.done.
	var doneEv *Event
	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-sub:
				if ev.Type == "check.done" {
					doneEv = &ev
					return true
				}
			default:
				return false
			}
		}
	}, time.Second, 5*time.Millisecond)

	require.NotNil(t, doneEv, "check.done must be published")
	assert.NotEmpty(t, doneEv.Err, "check.done must carry the BulkSave error")
	assert.Contains(t, doneEv.Err, "disk full")
	assert.Equal(t, 5, doneEv.Done)
	assert.Equal(t, 5, doneEv.Alive)
	result, found := s.CheckJob(id)
	require.True(t, found)
	assert.Equal(t, 5, result.Healthy)
	assert.Zero(t, result.Unhealthy)
	assert.Contains(t, result.Err, "disk full")

	// Exactly 2 BulkSave calls: the first batch (5 nodes) succeeded and was
	// persisted alive; the second failed and its 5 nodes were NOT updated —
	// they keep their original unchecked (Alive=false) state. BulkSave is an
	// upsert, so the store still holds all 10 IDs, but only the first 5 are
	// alive.
	assert.Equal(t, 2, st.CallCount(), "two batches attempted")
	all, err := st.Store.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, all, 10, "store still holds all 10 IDs (upsert semantics)")
	alive := 0
	for _, p := range all {
		if p.Alive {
			alive++
		}
	}
	assert.Equal(t, 5, alive, "only the pre-failure batch was persisted alive")
}

// --- Item 35: streaming progress callback persists batches + accumulates -----

// TestRunCheckStreamingProgress verifies the streaming path persists each
// batch as it completes, publishes incremental check.progress events with the
// running alive count, and publishes a final check.done.
func TestRunCheckStreamingProgress(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), nodes(10)))
	chk := &fakeProgressChecker{markAlive: true, batchSize: 5}
	s := New(&fakeFetcher{}, chk, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))
	sub := s.Subscribe()
	defer s.Unsubscribe(sub)

	id, err := s.TriggerCheck(context.Background())
	require.NoError(t, err)

	var progressEvts []Event
	var doneEv *Event
	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-sub:
				if ev.Type == "check.progress" {
					progressEvts = append(progressEvts, ev)
				}
				if ev.Type == "check.done" {
					doneEv = &ev
					return true
				}
			default:
				return false
			}
		}
	}, time.Second, 5*time.Millisecond)

	require.NotNil(t, doneEv)
	assert.Equal(t, id, doneEv.JobID)
	assert.Equal(t, 10, doneEv.Total)
	assert.Equal(t, 10, doneEv.Alive, "all 10 alive")
	// At least one incremental progress event was published with Done>0 before
	// the terminal done.
	require.NotEmpty(t, progressEvts, "incremental progress events published")
	// The last progress event should reflect the full batch processed.
	last := progressEvts[len(progressEvts)-1]
	assert.Greater(t, last.Done, 0)
	assert.Equal(t, 10, last.Total)

	// All 10 persisted alive (the streaming path persisted both batches).
	all, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, all, 10)
	for _, p := range all {
		assert.True(t, p.Alive)
		assert.Equal(t, model.StatusHealthy, p.Status)
		assert.Equal(t, 1, p.SuccessCount, "probe survival counter incremented")
	}

	// The checker received the batchSize hint.
	assert.Equal(t, 50, chk.gotBatchSz)
}

// --- Item 36: backgroundCtx lazy init when Start not called -------------------

// TestBackgroundCtxLazyInit verifies that a manual trigger before Start runs
// under a non-nil background context (context.Background()), so probes
// outlive the (absent) app root.
func TestBackgroundCtxLazyInit(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.BulkSave(context.Background(), nodes(2)))
	chk := &fakeProgressChecker{markAlive: true}
	s := New(&fakeFetcher{}, chk, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithClock(newFakeClock()))

	// Start NOT called. TriggerCheck must still run to completion.
	_, err := s.TriggerCheck(context.Background())
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !s.IsRunning() }, time.Second, 5*time.Millisecond)

	// The checker received a non-nil, uncanceled context.
	require.NotNil(t, chk.gotCtx)
	assert.NoError(t, chk.gotCtx.Err(), "background context is not cancelled")

	// Nodes persisted healthy (probes ran under the background context).
	all, _ := st.List(context.Background(), store.Filter{})
	require.Len(t, all, 2)
	for _, p := range all {
		assert.True(t, p.Alive)
	}
}

// --- Item 31: RefreshOnStartup ordering --------------------------------------

// TestRefreshOnStartupSequencing verifies that with RefreshOnStartup=true,
// Start runs fetch THEN check in order, and a fetch failure skips the check.
func TestRefreshOnStartupSequencing(t *testing.T) {
	t.Run("fetch_then_check", func(t *testing.T) {
		clk := newFakeClock()
		fetchCalls := make(chan int32, 4)
		var fCalls int32
		// Custom fetcher that records call order via a shared counter.
		f := &orderFetcher{onCall: func() { atomic.AddInt32(&fCalls, 1); fetchCalls <- atomic.LoadInt32(&fCalls) }}
		f.raws = []model.RawProxy{{Host: "new", Port: 9090, Scheme: "http", Raw: "new:9090"}}
		chk := &fakeChecker{markAllAlive: true}
		st := store.NewMemStore()
		s := New(f, chk, st, Config{
			FetchInterval:    time.Hour,
			CheckInterval:    time.Hour,
			RefreshOnStartup: true,
		}, WithClock(clk))

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.Start(ctx) }()
		defer func() { cancel(); wg.Wait() }()

		// Fetch runs first (counter 1), then check runs. We can't directly
		// observe check order, but we CAN assert the fetched node appears AND
		// gets checked healthy (proving check ran AFTER fetch on the fresh set).
		require.Eventually(t, func() bool {
			got, err := st.Get(context.Background(), model.ProxyID("new", 9090, "http"))
			return err == nil && got.Alive && got.Status == model.StatusHealthy
		}, time.Second, 5*time.Millisecond)
	})

	t.Run("fetch_failure_skips_check", func(t *testing.T) {
		clk := newFakeClock()
		f := &fakeFetcher{err: errors.New("fetch boom")}
		chk := &fakeChecker{markAllAlive: true}
		st := store.NewMemStore()
		s := New(f, chk, st, Config{
			FetchInterval:    time.Hour,
			CheckInterval:    time.Hour,
			RefreshOnStartup: true,
		}, WithClock(clk))

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.Start(ctx) }()
		defer func() { cancel(); wg.Wait() }()

		// Fetch failed → no nodes in store → check must NOT run.
		require.Eventually(t, func() bool { return f.callCount() >= 1 }, time.Second, 5*time.Millisecond)
		require.Eventually(t, func() bool { return f.callCount() >= 1 && chk.callCount() == 0 }, 500*time.Millisecond, 5*time.Millisecond,
			"check must not run when fetch fails / store is empty")
	})

	t.Run("empty_store_skips_check", func(t *testing.T) {
		clk := newFakeClock()
		f := &fakeFetcher{raws: nil} // fetch succeeds but yields 0 nodes
		chk := &fakeChecker{markAllAlive: true}
		st := store.NewMemStore()
		s := New(f, chk, st, Config{
			FetchInterval:    time.Hour,
			CheckInterval:    time.Hour,
			RefreshOnStartup: true,
		}, WithClock(clk))

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.Start(ctx) }()
		defer func() { cancel(); wg.Wait() }()

		// Fetch succeeds (0 nodes), store stays empty → check must not run.
		require.Eventually(t, func() bool { return f.callCount() >= 1 }, time.Second, 5*time.Millisecond)
		require.Eventually(t, func() bool { return f.callCount() >= 1 && chk.callCount() == 0 }, 500*time.Millisecond, 5*time.Millisecond,
			"check must not run on an empty store")
	})
}

// orderFetcher is a fetcher that calls onCall before returning, for ordering
// tests.
type orderFetcher struct {
	raws   []model.RawProxy
	onCall func()
}

func (f *orderFetcher) FetchAll(ctx context.Context) ([]model.RawProxy, error) {
	if f.onCall != nil {
		f.onCall()
	}
	return f.raws, nil
}

// --- Item 32: runRefreshAll fetch.start events (aggregate + per-source + done)

// TestRunRefreshAllEvents verifies the event sequence for a RefreshAll run:
// an aggregate fetch.start with Total, a per-source fetch.start with Source,
// and a final aggregate fetch.done with Total.
func TestRunRefreshAllEvents(t *testing.T) {
	st := store.NewMemStore()
	srcStore := st.(store.Store)
	id1 := store.SourceID("a", "u1")
	id2 := store.SourceID("b", "u2")
	require.NoError(t, srcStore.SaveSource(context.Background(), store.Source{ID: id1, Name: "a", Enabled: true}))
	require.NoError(t, srcStore.SaveSource(context.Background(), store.Source{ID: id2, Name: "b", Enabled: true}))
	mgr := &fakeSourceManager{raws: map[string][]model.RawProxy{
		id1: {{Host: "a", Port: 80, Scheme: "http", Raw: "a:80"}},
		id2: {{Host: "b", Port: 80, Scheme: "http", Raw: "b:80"}},
	}}
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithSourceStore(srcStore), WithSourceManager(mgr))
	sub := s.Subscribe()
	defer s.Unsubscribe(sub)

	jobID, err := s.RefreshAll(context.Background())
	require.NoError(t, err)

	var events []Event
	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-sub:
				events = append(events, ev)
				if ev.Type == "fetch.done" && ev.JobID == jobID && ev.Source == "" {
					return true
				}
			default:
				return false
			}
		}
	}, time.Second, 5*time.Millisecond)

	// First event: aggregate fetch.start with Total=2.
	require.NotEmpty(t, events)
	first := events[0]
	assert.Equal(t, "fetch.start", first.Type)
	assert.Equal(t, 2, first.Total, "aggregate fetch.start carries enabled-source count")

	// Per-source fetch.start events carry the Source name.
	var perSourceStarts []Event
	for _, ev := range events {
		if ev.Type == "fetch.start" && ev.Source != "" {
			perSourceStarts = append(perSourceStarts, ev)
		}
	}
	require.Len(t, perSourceStarts, 2, "one fetch.start per enabled source")

	// Final aggregate fetch.done with Total=2.
	last := events[len(events)-1]
	assert.Equal(t, "fetch.done", last.Type)
	assert.Equal(t, 2, last.Total)
}

// --- Item 33: runRefreshAll concurrency cap ----------------------------------

// TestRunRefreshAllConcurrency verifies RefreshAll refreshes sources with a
// bounded concurrency of 6. With 10 sources and each fetch blocking until a
// shared counter is observed, we assert at most 6 are in-flight at once.
func TestRunRefreshAllConcurrency(t *testing.T) {
	st := store.NewMemStore()
	srcStore := st.(store.Store)
	var active int32
	var maxActive int32
	var mu sync.Mutex
	// Build 10 enabled sources + a manager that tracks concurrency.
	mgr := &concurrencySourceManager{mu: &mu, active: &active, maxActive: &maxActive}
	srcIDs := make([]string, 10)
	for i := 0; i < 10; i++ {
		name := fmt.Sprintf("src-%d", i)
		id := store.SourceID(name, "u")
		srcIDs[i] = id
		require.NoError(t, srcStore.SaveSource(context.Background(), store.Source{ID: id, Name: name, Enabled: true}))
		mgr.raws = map[string][]model.RawProxy{}
	}
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithSourceStore(srcStore), WithSourceManager(mgr))
	sub := s.Subscribe()
	defer s.Unsubscribe(sub)
	jobID, err := s.RefreshAll(context.Background())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		for {
			select {
			case event := <-sub:
				if event.JobID == jobID && event.Type == "fetch.done" && event.Source == "" {
					return true
				}
			default:
				return false
			}
		}
	}, time.Second, 5*time.Millisecond)

	mu.Lock()
	got := *mgr.maxActive
	mu.Unlock()
	assert.LessOrEqual(t, got, int32(6), "concurrency capped at 6")
	assert.Greater(t, got, int32(1), "independent sources run concurrently")
}

type concurrencySourceManager struct {
	mu        *sync.Mutex
	active    *int32
	maxActive *int32
	raws      map[string][]model.RawProxy
}

func (m *concurrencySourceManager) FetchSource(_ context.Context, id string) ([]model.RawProxy, error) {
	cur := atomic.AddInt32(m.active, 1)
	m.mu.Lock()
	if cur > *m.maxActive {
		*m.maxActive = cur
	}
	m.mu.Unlock()
	// Hold the slot briefly so concurrency is observable.
	time.Sleep(10 * time.Millisecond)
	atomic.AddInt32(m.active, -1)
	return nil, nil
}

// --- Item 37: RefreshSource nil sourceStore + GetSource failure ---------------

// TestRefreshSourceNilSourceStore verifies RefreshSource still runs when
// sourceStore is nil (it just skips source-state persistence).
func TestRefreshSourceNilSourceStore(t *testing.T) {
	st := store.NewMemStore()
	mgr := &fakeSourceManager{raws: map[string][]model.RawProxy{
		"x": {{Host: "h", Port: 80, Scheme: "http", Raw: "h:80"}},
	}}
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithSourceManager(mgr)) // no WithSourceStore

	jobID, err := s.RefreshSource(context.Background(), "x")
	require.NoError(t, err)
	assert.NotEmpty(t, jobID)
	// Node was still saved.
	all, _ := st.List(context.Background(), store.Filter{})
	require.Len(t, all, 1)
}

// TestRefreshSourceGetSourceFails verifies a GetSource error is propagated.
func TestRefreshSourceGetSourceFails(t *testing.T) {
	st := store.NewMemStore()
	srcStore := st.(store.Store) // no source saved → GetSource returns ErrSourceNotFound
	mgr := &fakeSourceManager{raws: map[string][]model.RawProxy{}}
	s := New(&fakeFetcher{}, &fakeChecker{}, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour},
		WithClock(newFakeClock()), WithSourceStore(srcStore), WithSourceManager(mgr))

	_, err := s.RefreshSource(context.Background(), "nonexistent")
	require.Error(t, err)
	assert.ErrorIs(t, err, store.ErrSourceNotFound)
}

// --- Item 38: publish bus translation -----------------------------------------

// TestPublishBusTranslation verifies the scheduler's publish translates its
// internal Event into the corresponding eventbus.Event types.
func TestPublishBusTranslation(t *testing.T) {
	bus := eventbus.New()
	ch, cancel := bus.Subscribe()
	defer cancel()
	s := New(&fakeFetcher{}, &fakeChecker{}, store.NewMemStore(), Config{}, WithClock(newFakeClock()), WithEventBus(bus))

	// check.progress → eventbus.EventCheckProgress.
	s.publish(Event{JobID: "j1", Type: "check.progress", Done: 5, Total: 10, Alive: 4})
	// check.done → eventbus.EventCheckDone.
	s.publish(Event{JobID: "j2", Type: "check.done", Done: 10, Total: 10, Alive: 8})
	// fetch.done → eventbus.EventFetchDone.
	s.publish(Event{JobID: "j3", Type: "fetch.done", Total: 5, Source: "src"})
	// fetch.error → eventbus.EventFetchError (preserved, not translated to log).
	s.publish(Event{JobID: "j4", Type: "fetch.error", Err: "boom", Source: "src"})

	var got []eventbus.Event
	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-ch:
				got = append(got, ev)
				if len(got) >= 4 {
					return true
				}
			default:
				return false
			}
		}
	}, time.Second, 5*time.Millisecond)

	require.GreaterOrEqual(t, len(got), 4)
	types := map[eventbus.EventType]bool{}
	for _, ev := range got {
		types[ev.Type] = true
	}
	assert.True(t, types[eventbus.EventCheckProgress], "check.progress translated to bus")
	assert.True(t, types[eventbus.EventCheckDone], "check.done translated to bus")
	assert.True(t, types[eventbus.EventFetchDone], "fetch.done translated to bus")
	assert.True(t, types[eventbus.EventFetchError], "fetch.error preserved as fetch.error event")
}

// --- Item 39: Progress() with no active job ----------------------------------

// TestProgressNoActiveJob verifies Progress returns all-zero values when no
// check run is in flight.
func TestProgressNoActiveJob(t *testing.T) {
	s := New(&fakeFetcher{}, &fakeChecker{}, store.NewMemStore(), Config{}, WithClock(newFakeClock()))
	jobID, done, total, healthy, unhealthy := s.Progress()
	assert.Empty(t, jobID)
	assert.Zero(t, done)
	assert.Zero(t, total)
	assert.Zero(t, healthy)
	assert.Zero(t, unhealthy)
}

// --- Item 40: Subscribe channel full drops (default branch) ------------------

// TestSubscribeChannelFullDrops verifies that publishing to a full subscriber
// channel does not block (the default branch drops).
func TestSubscribeChannelFullDrops(t *testing.T) {
	s := New(&fakeFetcher{}, &fakeChecker{}, store.NewMemStore(), Config{}, WithClock(newFakeClock()))
	// Subscribe creates a buffered-16 channel. Fill it, then publish more —
	// the publish call must not block.
	sub := s.Subscribe()
	defer s.Unsubscribe(sub)
	// Drain any pre-existing events first.
	for {
		select {
		case <-sub:
		default:
			goto full
		}
	}
full:
	// Fill the channel.
	for i := 0; i < 16; i++ {
		select {
		case sub <- Event{Type: "check.progress"}:
		default:
		}
	}
	// Now publish more events; publish must not block. Use a timeout to
	// detect a hang.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			s.publish(Event{Type: "check.progress", Done: i})
		}
		close(done)
	}()
	select {
	case <-done:
		// Success: publish did not block.
	case <-time.After(time.Second):
		t.Fatal("publish blocked on full subscriber channel")
	}
}

// --- helpers -----------------------------------------------------------------

// nodes returns n test proxies with IDs n0..nN-1.
func nodes(n int) []model.Proxy {
	out := make([]model.Proxy, n)
	for i := 0; i < n; i++ {
		out[i] = model.Proxy{
			ID:      fmt.Sprintf("n%d", i),
			Host:    fmt.Sprintf("h%d", i),
			Port:    80,
			Scheme:  model.SchemeHTTP,
			Enabled: true,
		}
	}
	return out
}
