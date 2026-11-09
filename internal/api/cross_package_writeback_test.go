package api

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/nodelock"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// overlapStore records the maximum number of concurrent node read-modify-write
// sections. Each Get increments the counter and then waits (up to delay) for a
// second Get to arrive before releasing it, so an unserialized implementation
// reliably observes two overlapping windows while a serialized one never does.
// The counter is released when Get returns; because both write paths hold their
// lock across Get→Save, two Gets overlapping is exactly two writeback windows
// overlapping.
type overlapStore struct {
	store.Store
	inCritical int32
	maxSeen    int32
	secondSeen chan struct{}
	once       sync.Once
	delay      time.Duration
}

func (g *overlapStore) Get(ctx context.Context, id string) (model.Proxy, error) {
	n := atomic.AddInt32(&g.inCritical, 1)
	for {
		old := atomic.LoadInt32(&g.maxSeen)
		if n <= old || atomic.CompareAndSwapInt32(&g.maxSeen, old, n) {
			break
		}
	}
	if n >= 2 {
		g.once.Do(func() { close(g.secondSeen) })
	} else {
		// Give a concurrent writeback a chance to overlap; if the shared guard is
		// working the second never arrives and we proceed after the timeout.
		select {
		case <-g.secondSeen:
		case <-time.After(g.delay):
		}
	}
	defer atomic.AddInt32(&g.inCritical, -1)
	return g.Store.Get(ctx, id)
}

// crossFakeChecker is a non-streaming scheduler.Checker (no CheckWithProgress)
// so runCheckWithJob takes the batch path that ends in persistCheckedBatch.
type crossFakeChecker struct{ calls int32 }

func (c *crossFakeChecker) Check(_ context.Context, ps []model.Proxy) []model.Proxy {
	atomic.AddInt32(&c.calls, 1)
	return ps
}

// TestCrossPackageNodeWritebackSerializes is the regression guard for the
// cross-package node clobber: internal/scheduler's persistCheckedBatch and
// internal/api's persistProbe each do Get→merge→write under their OWN lock, so a
// scheduler writeback landing inside a probe's Get→Save window (or vice versa)
// was reverted to the reader's pre-read snapshot. With one shared nodelock.Guard
// injected into both, the two paths must never overlap. The store widens each
// Get window and records concurrency, so an unserialized pair drives maxSeen to
// 2 and fails.
func TestCrossPackageNodeWritebackSerializes(t *testing.T) {
	shared := nodelock.New()
	st := &overlapStore{
		Store:      store.NewMemStore(),
		secondSeen: make(chan struct{}),
		delay:      200 * time.Millisecond,
	}
	ctx := context.Background()
	id := model.ProxyID("9.9.9.9", 1080, model.SchemeHTTP)
	p := model.Proxy{ID: id, Host: "9.9.9.9", Port: 1080, Scheme: model.SchemeHTTP,
		Enabled: true, Alive: true, Raw: "9.9.9.9:1080"}
	require.NoError(t, st.Store.Save(ctx, p))

	chk := &crossFakeChecker{}
	sched := scheduler.New(nil, chk, st, scheduler.Config{}, scheduler.WithNodeWriteGuard(shared))
	srv := New(st, sched, &config.Config{}, "", WithNodeWriteGuard(shared))

	sub := sched.Subscribe()
	defer sched.Unsubscribe(sub)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, err := sched.TriggerCheck(context.Background())
		require.NoError(t, err)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, _ = srv.persistProbe(ctx, p)
	}()
	close(start)

	// Wait for the background check run to finish, then for both goroutines.
	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-sub:
				if ev.Type == "check.done" {
					return true
				}
			default:
				return false
			}
		}
	}, 5*time.Second, 5*time.Millisecond)
	wg.Wait()

	require.Positive(t, atomic.LoadInt32(&chk.calls), "scheduler check must have run")
	assert.EqualValues(t, 1, atomic.LoadInt32(&st.maxSeen),
		"a scheduler check writeback and an api probe must never overlap their read-modify-write windows")
}
