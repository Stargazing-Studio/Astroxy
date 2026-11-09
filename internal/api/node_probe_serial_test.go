package api

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// probeGuardStore wraps a store and records the maximum number of concurrent
// persistProbe read-modify-write sections. Get sleeps while "inside" the
// section so that, if two probes were allowed to overlap, the second would
// enter Get during the first's sleep and drive maxSeen above 1.
type probeGuardStore struct {
	store.Store
	inCritical int32
	maxSeen    int32
	delay      time.Duration
}

func (g *probeGuardStore) Get(ctx context.Context, id string) (model.Proxy, error) {
	n := atomic.AddInt32(&g.inCritical, 1)
	for {
		old := atomic.LoadInt32(&g.maxSeen)
		if n <= old || atomic.CompareAndSwapInt32(&g.maxSeen, old, n) {
			break
		}
	}
	time.Sleep(g.delay)
	p, err := g.Store.Get(ctx, id)
	if err != nil {
		atomic.AddInt32(&g.inCritical, -1)
	}
	return p, err
}

func (g *probeGuardStore) Save(ctx context.Context, p model.Proxy) error {
	err := g.Store.Save(ctx, p)
	atomic.AddInt32(&g.inCritical, -1)
	return err
}

// TestNodeProbeSerializesReadModifyWrite is the regression guard for the probe
// clobber: persistProbe's Get -> merge -> Save must not interleave with another
// probe's, or the later Save rewrites operator-owned fields (Raw, Transport,
// Name) from its pre-probe snapshot. The guard store widens the Get window so
// an unserialized implementation would overlap and fail.
func TestNodeProbeSerializesReadModifyWrite(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()
	guard := &probeGuardStore{Store: st, delay: 50 * time.Millisecond}
	s.store = guard

	p := model.Proxy{
		ID:   model.ProxyID("9.9.9.9", 1080, model.SchemeHTTP),
		Host: "9.9.9.9", Port: 1080, Scheme: model.SchemeHTTP, Enabled: true, Name: "n",
	}
	require.NoError(t, st.Save(ctx, p))

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _ = s.persistProbe(ctx, p)
		}()
	}
	close(start)
	wg.Wait()

	assert.EqualValues(t, 1, atomic.LoadInt32(&guard.maxSeen),
		"persistProbe must serialize its read-modify-write against other probes")
}
