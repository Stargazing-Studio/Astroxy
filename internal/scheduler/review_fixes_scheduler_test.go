package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReviewCredentialVariantsSurvivePersistence (R10): dedup distinguishes two
// nodes only by their password, but the storage primary key must distinguish them
// too — otherwise the second insert overwrites the first.
func TestReviewCredentialVariantsSurvivePersistence(t *testing.T) {
	st := store.NewMemStore()
	s := New(nil, &fakeChecker{}, st, Config{})
	var ps []model.Proxy
	for _, password := range []string{"review-one", "review-two"} {
		ps = append(ps, DefaultRawToProxy(model.RawProxy{Host: "192.0.2.1", Port: 8388, Scheme: "ss", Password: password}, "review"))
	}
	ps = dedupByHostPort(ps)
	require.Len(t, ps, 2)
	require.NoError(t, s.saveFetched(context.Background(), ps))
	stored, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	assert.Len(t, stored, 2, "different config hashes collide on the host:port:scheme primary key")
}

// TestReviewFetchPreservesEgressIP (R21): a re-fetch of an unchanged config must
// not erase the measured exit IP.
func TestReviewFetchPreservesEgressIP(t *testing.T) {
	st := store.NewMemStore()
	s := New(nil, &fakeChecker{}, st, Config{})
	raw := model.RawProxy{Host: "192.0.2.1", Port: 8080, Scheme: "http"}
	p := DefaultRawToProxy(raw, "review")
	p.EgressIP = "198.51.100.9"
	require.NoError(t, st.Save(context.Background(), p))
	require.NoError(t, s.saveFetched(context.Background(), []model.Proxy{DefaultRawToProxy(raw, "review")}))
	got, err := st.Get(context.Background(), p.ID)
	require.NoError(t, err)
	assert.Equal(t, p.EgressIP, got.EgressIP, "periodic fetch erased sticky identity")
}

// reviewInterleavingChecker runs during() synchronously inside the probe, so the
// operator's disable/delete lands between the store snapshot and the writeback.
type reviewInterleavingChecker struct{ during func() }

func (c reviewInterleavingChecker) Check(_ context.Context, ps []model.Proxy) []model.Proxy {
	c.during()
	return ps
}

func (c reviewInterleavingChecker) CheckWithProgress(_ context.Context, ps []model.Proxy, progress checker.Progress, _ ...int) []model.Proxy {
	c.during()
	_ = progress(ps)
	return ps
}

// TestReviewCheckMustNotUndoOperatorChanges (R09): a check that was handed a
// stale snapshot must not re-enable a disabled node or resurrect a deleted one.
func TestReviewCheckMustNotUndoOperatorChanges(t *testing.T) {
	for _, action := range []string{"disable", "delete"} {
		t.Run(action, func(t *testing.T) {
			st := store.NewMemStore()
			p := model.Proxy{ID: "review", Enabled: true, Alive: true, Status: model.StatusHealthy}
			require.NoError(t, st.Save(context.Background(), p))
			c := reviewInterleavingChecker{during: func() {
				if action == "delete" {
					require.NoError(t, st.Delete(context.Background(), p.ID))
				} else {
					p.Enabled = false
					p.Status = model.StatusDisabled
					require.NoError(t, st.Save(context.Background(), p))
				}
			}}
			s := New(nil, c, st, Config{})
			require.NoError(t, s.runCheck(context.Background()))
			got, err := st.Get(context.Background(), p.ID)
			if action == "delete" {
				assert.ErrorIs(t, err, store.ErrNotFound, "deleted node resurrected")
			} else {
				require.NoError(t, err)
				assert.False(t, got.Enabled, "disabled node re-enabled")
			}
		})
	}
}

// TestReviewRefreshOnStartupFalseDoesNotFetch (R20): false must mean "only start
// the tickers", not "kick both loops immediately and concurrently".
func TestReviewRefreshOnStartupFalseDoesNotFetch(t *testing.T) {
	f := &fakeFetcher{}
	c := &fakeChecker{}
	s := New(f, c, store.NewMemStore(), Config{FetchInterval: time.Hour, CheckInterval: time.Hour, RefreshOnStartup: false})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Start(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	assert.Zero(t, f.callCount(), "startup flag false still triggered fetch")
	assert.Zero(t, c.callCount(), "startup flag false still triggered check")
}
