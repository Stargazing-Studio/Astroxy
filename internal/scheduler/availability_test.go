package scheduler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func TestCheckCandidatesRespectLifecycle(t *testing.T) {
	now := time.Now()
	s := New(nil, &fakeChecker{}, store.NewMemStore(), Config{})
	node := func(id string) model.Proxy { return model.Proxy{ID: id, Scheme: model.SchemeHTTP, Enabled: true} }
	disabled, manual, cooling, waiting, unsupported := node("disabled"), node("manual"), node("cooling"), node("waiting"), node("unsupported")
	disabled.Enabled = false
	manual.Status = model.StatusBlacklisted
	cooling.Status, cooling.AutoBlacklisted, cooling.QuarantinedUntil = model.StatusBlacklisted, true, now.Add(time.Minute)
	waiting.NextCheckAt = now.Add(time.Hour)
	unsupported.Scheme, unsupported.Transport = model.SchemeVMess, &model.Transport{Network: "ws"}
	healthy, pending, retry := node("healthy"), node("pending"), node("retry")
	healthy.Alive, healthy.LastCheck = true, now.Add(-time.Minute)
	retry.LastCheck = now.Add(-time.Minute)
	nodes := []model.Proxy{retry, pending, disabled, manual, cooling, waiting, unsupported, healthy}
	ids := func(ps []model.Proxy) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.ID)
		}
		return out
	}
	assert.Equal(t, []string{"healthy", "pending", "retry"}, ids(s.checkCandidates(nodes, false)))
	assert.Equal(t, []string{"healthy", "pending", "waiting", "retry"}, ids(s.checkCandidates(nodes, true)))
}

func TestIsolationNeedsProbeAfterCooldown(t *testing.T) {
	now := time.Now()
	p := model.Proxy{ID: "node", Scheme: model.SchemeHTTP, Enabled: true, Alive: true, Status: model.StatusBlacklisted,
		AutoBlacklisted: true, QuarantinedUntil: now.Add(-time.Minute), LastCheck: now.Add(-2 * time.Minute)}
	assert.Equal(t, model.StatusBlacklisted, deriveStatus(p))
	p.LastCheck = now
	assert.Equal(t, model.StatusHealthy, deriveStatus(p))
	p.AutoBlacklisted = false
	assert.Equal(t, model.StatusBlacklisted, deriveStatus(p))
}

func TestRecoveryResetsForwardFailureStreak(t *testing.T) {
	ctx := context.Background()
	st, m := store.NewMemStore(), metrics.New(0)
	p := model.Proxy{ID: "node", Scheme: model.SchemeHTTP, Enabled: true, Status: model.StatusBlacklisted,
		AutoBlacklisted: true, QuarantinedUntil: time.Now().Add(-time.Minute)}
	require.NoError(t, st.Save(ctx, p))
	for i := 0; i < 3; i++ {
		m.RecordFailure(p.ID)
	}
	s := New(nil, &fakeChecker{}, st, Config{}, WithMetrics(m))
	p.Alive, p.LastCheck = true, time.Now()
	require.NoError(t, s.persistCheckedBatch(ctx, []model.Proxy{p}))
	got, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	assert.False(t, got.AutoBlacklisted)
	assert.Equal(t, model.StatusHealthy, got.Status)
	assert.Equal(t, int64(1), m.RecordFailure(p.ID))
}

type servingRefreshChecker struct {
	started, release chan struct{}
	maintenance      chan []model.Proxy
	calls            atomic.Int32
}

func (c *servingRefreshChecker) Check(_ context.Context, nodes []model.Proxy) []model.Proxy {
	started := time.Now()
	if c.calls.Add(1) == 1 {
		close(c.started)
		<-c.release
		for i := range nodes {
			nodes[i].Alive = false
			nodes[i].LastCheck = started
		}
	} else {
		c.maintenance <- append([]model.Proxy(nil), nodes...)
		for i := range nodes {
			nodes[i].Alive = true
			nodes[i].LastCheck = started
		}
	}
	return nodes
}

func TestServingNodesRefreshDuringFullScan(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemStore()
	old := time.Now().Add(-10 * time.Minute)
	require.NoError(t, st.BulkSave(ctx, []model.Proxy{
		{ID: "serving", Scheme: model.SchemeHTTP, Enabled: true, Alive: true, LastCheck: old},
		{ID: "pending", Scheme: model.SchemeHTTP, Enabled: true},
	}))
	chk := &servingRefreshChecker{started: make(chan struct{}), release: make(chan struct{}), maintenance: make(chan []model.Proxy, 1)}
	clk := newFakeClock()
	clk.now = time.Now()
	s := New(nil, chk, st, Config{CheckInterval: time.Minute}, WithClock(clk))
	done := make(chan struct{})
	go func() { s.checkLoop(ctx); close(done) }()
	require.Eventually(t, func() bool {
		clk.mu.Lock()
		defer clk.mu.Unlock()
		return len(clk.tickers) > 0
	}, time.Second, time.Millisecond)
	clk.tick()
	select {
	case <-chk.started:
	case <-time.After(time.Second):
		t.Fatal("full scan did not start")
	}
	defer func() { close(chk.release); s.jobWg.Wait() }()
	clk.tick()
	select {
	case nodes := <-chk.maintenance:
		require.Len(t, nodes, 1)
		assert.Equal(t, "serving", nodes[0].ID)
	case <-time.After(time.Second):
		t.Fatal("full scan blocked serving-node refresh")
	}
	require.Eventually(t, func() bool { p, _ := st.Get(ctx, "serving"); return p.Alive && p.LastCheck.After(old) }, time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("check loop did not stop")
	}
}
