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

	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func startTestScheduler(t *testing.T, s *Scheduler) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Start(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("scheduler did not stop")
		}
	})
	require.Eventually(t, func() bool {
		s.rootCtxMu.Lock()
		defer s.rootCtxMu.Unlock()
		return s.rootCtx != nil
	}, time.Second, time.Millisecond)
}

func TestAutoRefreshCanBeEnabledAndDisabledLive(t *testing.T) {
	f := &fakeFetcher{}
	cfg := Config{FetchInterval: 10 * time.Millisecond, CheckInterval: time.Hour, DisableFetch: true}
	s := New(f, nil, store.NewMemStore(), cfg)
	startTestScheduler(t, s)
	time.Sleep(30 * time.Millisecond)
	assert.Zero(t, f.callCount())
	cfg.DisableFetch = false
	s.UpdateConfig(cfg)
	require.Eventually(t, func() bool { return f.callCount() > 0 }, time.Second, time.Millisecond)
	cfg.DisableFetch = true
	s.UpdateConfig(cfg)
	time.Sleep(20 * time.Millisecond)
	before := f.callCount()
	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, before, f.callCount())
}

func TestShorterIntervalsApplyBeforeTheOldTick(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "check", Host: "192.0.2.1", Scheme: model.SchemeHTTP, Enabled: true}))
	f, chk := &fakeFetcher{}, &fakeChecker{markAllAlive: true}
	cfg := Config{FetchInterval: time.Hour, CheckInterval: time.Hour}
	s := New(f, chk, st, cfg)
	startTestScheduler(t, s)
	time.Sleep(20 * time.Millisecond)
	cfg.FetchInterval, cfg.CheckInterval = 10*time.Millisecond, 10*time.Millisecond
	s.UpdateConfig(cfg)
	require.Eventually(t, func() bool { return f.callCount() > 0 && chk.callCount() > 0 }, time.Second, time.Millisecond)
}

func TestReaperCanBeEnabledAfterStartup(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "expired", Scheme: "http", Source: "source", ExpiresAt: time.Now().Add(-time.Hour)}))
	cfg := Config{FetchInterval: time.Hour, CheckInterval: time.Hour}
	s := New(nil, nil, st, cfg)
	startTestScheduler(t, s)
	time.Sleep(20 * time.Millisecond)
	cfg.ReaperInterval = 10 * time.Millisecond
	s.UpdateConfig(cfg)
	require.Eventually(t, func() bool { _, err := st.Get(context.Background(), "expired"); return err == store.ErrNotFound }, time.Second, time.Millisecond)
}

func TestPeriodicFetchUsesSourceDeadlinesAndManualRefreshForcesAll(t *testing.T) {
	st := store.NewMemStore()
	ctx := context.Background()
	for _, src := range []store.Source{
		{ID: "fast", Enabled: true, RefreshInterval: "20ms", LastRefresh: time.Now()},
		{ID: "slow", Enabled: true, RefreshInterval: "1h", LastRefresh: time.Now()},
		{ID: "disabled", Enabled: false, RefreshInterval: "1ms"},
		{ID: "manual", Type: "manual", Enabled: true, RefreshInterval: "1ms"},
	} {
		require.NoError(t, st.SaveSource(ctx, src))
	}
	var fast, slow, skipped atomic.Int32
	mgr := sourceFetchFunc(func(_ context.Context, id string) ([]model.RawProxy, error) {
		switch id {
		case "fast":
			fast.Add(1)
		case "slow":
			slow.Add(1)
		default:
			skipped.Add(1)
		}
		return nil, nil
	})
	s := New(nil, nil, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithSourceStore(st), WithSourceManager(mgr))
	startTestScheduler(t, s)
	require.Eventually(t, func() bool { return fast.Load() > 0 }, time.Second, time.Millisecond)
	assert.Zero(t, slow.Load())
	require.NoError(t, s.TriggerFetch(ctx))
	assert.Equal(t, int32(1), slow.Load())
	assert.Zero(t, skipped.Load())
}

func TestSlowSourceDoesNotDelayOtherSourceDeadlines(t *testing.T) {
	st := store.NewMemStore()
	for _, id := range []string{"slow", "fast"} {
		require.NoError(t, st.SaveSource(context.Background(), store.Source{ID: id, Enabled: true, RefreshInterval: "20ms"}))
	}
	var fast, slow atomic.Int32
	mgr := sourceFetchFunc(func(ctx context.Context, id string) ([]model.RawProxy, error) {
		if id == "slow" {
			slow.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		fast.Add(1)
		return nil, nil
	})
	s := New(nil, nil, st, Config{FetchInterval: time.Hour, CheckInterval: time.Hour}, WithSourceStore(st), WithSourceManager(mgr))
	startTestScheduler(t, s)
	require.Eventually(t, func() bool { return fast.Load() >= 2 }, time.Second, time.Millisecond)
	assert.Equal(t, int32(1), slow.Load())
}

func TestShutdownWaitsForDirectSourceRefreshCleanup(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.SaveSource(context.Background(), store.Source{ID: "source", Enabled: true}))
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseCleanup := sync.OnceFunc(func() { close(release) })
	defer releaseCleanup()
	mgr := sourceFetchFunc(func(ctx context.Context, _ string) ([]model.RawProxy, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
		return nil, ctx.Err()
	})
	s := New(nil, nil, st, Config{DisableFetch: true}, WithSourceStore(st), WithSourceManager(mgr))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	go func() { _ = s.Start(ctx); close(stopped) }()
	require.Eventually(t, func() bool {
		s.rootCtxMu.Lock()
		defer s.rootCtxMu.Unlock()
		return s.rootCtx != nil
	}, time.Second, time.Millisecond)
	go func() { _, _ = s.RefreshSource(context.Background(), "source") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("source did not start")
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("source did not observe cancellation")
	}
	select {
	case <-stopped:
		t.Fatal("scheduler stopped before the direct refresh completed cleanup")
	case <-time.After(20 * time.Millisecond):
	}
	releaseCleanup()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop after source cleanup")
	}
}

func TestSourceDeadlineUsesCurrentIntervalAndGlobalFallback(t *testing.T) {
	st := store.NewMemStore()
	clk := newFakeClock()
	started := clk.Now()
	ctx := context.Background()
	require.NoError(t, st.SaveSource(ctx, store.Source{ID: "source", Enabled: true, LastRefresh: started, RefreshInterval: "1h", NextRefresh: started.Add(24 * time.Hour)}))
	s := New(nil, nil, st, Config{}, WithClock(clk), WithSourceStore(st))
	clk.mu.Lock()
	clk.now = started.Add(time.Hour)
	clk.mu.Unlock()
	due, _, err := s.sourceSchedule(ctx, started, 24*time.Hour)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.NoError(t, st.UpdateSource(ctx, "source", func(src *store.Source) error {
		src.RefreshInterval = ""
		return nil
	}))
	due, delay, err := s.sourceSchedule(ctx, started, 2*time.Hour)
	require.NoError(t, err)
	assert.Empty(t, due)
	assert.Equal(t, time.Hour, delay)
}

type sourceUpdateFailure struct {
	SourceStore
	err error
}

func (s *sourceUpdateFailure) UpdateSource(ctx context.Context, id string, update func(*store.Source) error) error {
	if s.err != nil {
		return s.err
	}
	return s.SourceStore.UpdateSource(ctx, id, update)
}

func TestSourceWritebackFailureBackoffDoesNotDelayOtherSources(t *testing.T) {
	st := store.NewMemStore()
	clk := newFakeClock()
	src := store.Source{ID: "failed", Enabled: true, RefreshInterval: "1ms"}
	require.NoError(t, st.SaveSource(context.Background(), src))
	require.NoError(t, st.SaveSource(context.Background(), store.Source{ID: "other", Enabled: true, RefreshInterval: "1ms"}))
	writeErr := errors.New("source state write failed")
	failing := &sourceUpdateFailure{SourceStore: st, err: writeErr}
	mgr := sourceFetchFunc(func(context.Context, string) ([]model.RawProxy, error) { return nil, nil })
	s := New(nil, nil, st, Config{FetchInterval: time.Hour}, WithClock(clk), WithSourceStore(failing), WithSourceManager(mgr))
	_, err := s.RefreshSource(context.Background(), src.ID)
	require.ErrorIs(t, err, writeErr)
	due, delay, err := s.sourceSchedule(context.Background(), clk.Now().Add(-time.Hour), time.Hour)
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, "other", due[0].ID)
	assert.Equal(t, time.Second, delay)
	assert.Equal(t, clk.Now().Add(time.Second), s.NextSourceRefresh(src))

	failing.err = nil
	_, err = s.RefreshSource(context.Background(), src.ID)
	require.NoError(t, err)
	saved, err := st.GetSource(context.Background(), src.ID)
	require.NoError(t, err)
	assert.Equal(t, clk.Now().Add(time.Millisecond), s.NextSourceRefresh(saved))
}

type pausedSourceList struct {
	SourceStore
	listed  chan struct{}
	release chan struct{}
}

func (s *pausedSourceList) ListSources(ctx context.Context) ([]store.Source, error) {
	sources, err := s.SourceStore.ListSources(ctx)
	close(s.listed)
	<-s.release
	return sources, err
}

func TestSourceScheduleSkipsRefreshThatCompletesDuringRead(t *testing.T) {
	st := store.NewMemStore()
	clk := newFakeClock()
	ctx := context.Background()
	started := clk.Now().Add(-time.Hour)
	require.NoError(t, st.SaveSource(ctx, store.Source{ID: "source", Enabled: true, LastRefresh: started, RefreshInterval: "1m"}))
	paused := &pausedSourceList{SourceStore: st, listed: make(chan struct{}), release: make(chan struct{})}
	s := New(nil, nil, st, Config{}, WithClock(clk), WithSourceStore(paused))
	job, owner, err := s.beginSourceRefresh(ctx, "source")
	require.NoError(t, err)
	require.True(t, owner)
	type result struct {
		due []store.Source
		err error
	}
	scheduled := make(chan result, 1)
	go func() {
		due, _, err := s.sourceSchedule(ctx, started, time.Hour)
		scheduled <- result{due, err}
	}()
	<-paused.listed
	require.NoError(t, st.UpdateSource(ctx, "source", func(src *store.Source) error {
		src.LastRefresh = clk.Now()
		return nil
	}))
	finished := make(chan struct{})
	go func() { s.finishSourceRefresh("source", job, nil); close(finished) }()
	select {
	case <-finished:
	case <-time.After(20 * time.Millisecond):
	}
	close(paused.release)
	got := <-scheduled
	require.NoError(t, got.err)
	assert.Empty(t, got.due)
	<-finished
}

func TestOverdueSourceWaitsForFirstScheduledIntervalAfterRestart(t *testing.T) {
	st := store.NewMemStore()
	clk := newFakeClock()
	started := clk.Now()
	src := store.Source{ID: "stale", Enabled: true, LastRefresh: started.Add(-24 * time.Hour), RefreshInterval: "1h"}
	require.NoError(t, st.SaveSource(context.Background(), src))
	s := New(nil, nil, st, Config{FetchInterval: 6 * time.Hour}, WithClock(clk), WithSourceStore(st))
	s.startedAt = started
	due, delay, err := s.sourceSchedule(context.Background(), started, 6*time.Hour)
	require.NoError(t, err)
	assert.Empty(t, due)
	assert.Equal(t, time.Hour, delay)
	assert.Equal(t, started.Add(time.Hour), s.NextSourceRefresh(src))
}

func TestConcurrentSourceRefreshSharesOneFetchAndJob(t *testing.T) {
	st := store.NewMemStore()
	ctx := context.Background()
	require.NoError(t, st.SaveSource(ctx, store.Source{ID: "source", Enabled: true}))
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	mgr := sourceFetchFunc(func(context.Context, string) ([]model.RawProxy, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return nil, nil
	})
	s := New(nil, nil, st, Config{}, WithSourceStore(st), WithSourceManager(mgr))
	type result struct {
		id  string
		err error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() { id, err := s.RefreshSource(ctx, "source"); results <- result{id, err} }()
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	close(release)
	a, b := <-results, <-results
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	assert.Equal(t, a.id, b.id)
	assert.Equal(t, int32(1), calls.Load())
}

func TestShutdownCancelsQueuedSourceRefreshesWithoutOverwritingTheirState(t *testing.T) {
	st := store.NewMemStore()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := 0; i < 10; i++ {
		require.NoError(t, st.SaveSource(ctx, store.Source{ID: fmt.Sprint(i), Enabled: true}))
	}
	var calls atomic.Int32
	mgr := sourceFetchFunc(func(ctx context.Context, id string) ([]model.RawProxy, error) {
		calls.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	s := New(nil, nil, st, Config{DisableFetch: true}, WithSourceStore(st), WithSourceManager(mgr))
	done := make(chan struct{})
	go func() { _ = s.Start(ctx); close(done) }()
	require.Eventually(t, func() bool {
		s.rootCtxMu.Lock()
		defer s.rootCtxMu.Unlock()
		return s.rootCtx != nil
	}, time.Second, time.Millisecond)
	_, err := s.RefreshAll(ctx)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return calls.Load() == 6 }, time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown left source jobs running")
	}
	assert.Equal(t, int32(6), calls.Load())
	sources, err := st.ListSources(context.Background())
	require.NoError(t, err)
	for _, src := range sources {
		assert.True(t, src.LastRefresh.IsZero())
		assert.Empty(t, src.LastError)
	}
	_, err = s.RefreshAll(context.Background())
	assert.ErrorIs(t, err, context.Canceled)
}

func TestSourceFetchEventsCarryIdentityForDuplicateNames(t *testing.T) {
	bus := eventbus.New()
	events, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	st := store.NewMemStore()
	require.NoError(t, st.SaveSource(context.Background(), store.Source{ID: "one", Name: "same", Enabled: true}))
	mgr := sourceFetchFunc(func(context.Context, string) ([]model.RawProxy, error) { return nil, nil })
	s := New(nil, nil, st, Config{}, WithSourceStore(st), WithSourceManager(mgr), WithEventBus(bus))
	_, err := s.RefreshSource(context.Background(), "one")
	require.NoError(t, err)
	for _, kind := range []eventbus.EventType{eventbus.EventFetchStart, eventbus.EventFetchDone} {
		select {
		case event := <-events:
			assert.Equal(t, kind, event.Type)
			assert.Equal(t, "one", event.SourceID)
			assert.Equal(t, "same", event.Source)
		case <-time.After(time.Second):
			t.Fatal("missing source event")
		}
	}
}
