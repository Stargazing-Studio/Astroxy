package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// Disabled scheduling keeps startup and manual refresh independent.
func TestAutoRefreshDisabledSuppressesFetchLoop(t *testing.T) {
	clk := newFakeClock()
	f := &fakeFetcher{raws: []model.RawProxy{{Host: "h", Port: 80, Scheme: "http", Raw: "h:80"}}}
	st := store.NewMemStore()
	s := New(f, &fakeChecker{markAllAlive: true}, st, Config{
		FetchInterval:    time.Second,
		CheckInterval:    time.Hour, // keep the check loop quiet
		RefreshOnStartup: false,
		DisableFetch:     true,
	}, WithClock(clk))

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Start(ctx) }()

	// Let Start register its tickers, then tick several times.
	time.Sleep(20 * time.Millisecond)
	clk.tick()
	clk.tick()
	clk.tick()
	time.Sleep(20 * time.Millisecond)

	assert.Equal(t, int32(0), f.callCount(), "auto_refresh=false must not run the fetch loop")

	cancel()
	wg.Wait()
}

// TestAutoRefreshEnabledStartsFetchLoop is the control for the test above: with
// DisableFetch false the fetch loop fires on a tick.
func TestAutoRefreshEnabledStartsFetchLoop(t *testing.T) {
	clk := newFakeClock()
	f := &fakeFetcher{raws: []model.RawProxy{{Host: "h", Port: 80, Scheme: "http", Raw: "h:80"}}}
	st := store.NewMemStore()
	s := New(f, &fakeChecker{markAllAlive: true}, st, Config{
		FetchInterval:    time.Second,
		CheckInterval:    time.Hour,
		RefreshOnStartup: false,
	}, WithClock(clk))

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Start(ctx) }()

	time.Sleep(20 * time.Millisecond)
	clk.tick()
	require.Eventually(t, func() bool { return f.callCount() >= 1 }, 2*time.Second, 5*time.Millisecond)

	cancel()
	wg.Wait()
}
