package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestSourceDiscoveryMergeAndYield(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	clk := newFakeClock()
	clk.now = time.Now()
	for _, id := range []string{"one", "two"} {
		require.NoError(t, st.SaveSource(ctx, store.Source{ID: id, Name: id, Enabled: true}))
	}
	s := New(nil, nil, st, Config{}, WithClock(clk), WithSourceStore(st))
	p := DefaultRawToProxy(model.RawProxy{Host: "proxy.example", Port: 8080, Scheme: "http", SourceID: "one"}, "one")
	var first store.SourceYield
	require.NoError(t, s.saveFetchedMeasured(ctx, []model.Proxy{p}, &first))
	require.Equal(t, 1, first.New)
	p.SourceID, p.Source = "two", "two"
	var second store.SourceYield
	require.NoError(t, s.saveFetchedMeasured(ctx, []model.Proxy{p}, &second))
	require.Equal(t, 1, second.Existing)
	require.Zero(t, second.New)
	stored, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, stored.DiscoverySources(), 2)
	for _, id := range []string{"one", "two"} {
		nodes, err := st.List(ctx, store.Filter{SourceID: id})
		require.NoError(t, err)
		require.Len(t, nodes, 1)
	}
	stored.Alive, stored.Enabled = true, true
	stored.LastCheck = clk.Now()
	stored.HealthExpiresAt = clk.Now().Add(time.Hour)
	stored.IPQualityStatus = "evaluated"
	stored.IPQualityScore = 85
	require.NoError(t, st.Save(ctx, stored))
	s.updateSourceQuality(ctx)
	for _, id := range []string{"one", "two"} {
		src, err := st.GetSource(ctx, id)
		require.NoError(t, err)
		require.Equal(t, 1, src.AssociatedCount)
		require.Equal(t, 1, src.HealthyCount)
		require.Equal(t, 1, src.HighQualityCount)
	}
	_, err = st.RetireNodes(ctx, []model.Proxy{stored}, clk.Now().Add(time.Hour), clk.Now())
	require.NoError(t, err)
	var cooled store.SourceYield
	require.NoError(t, s.saveFetchedMeasured(ctx, []model.Proxy{p}, &cooled))
	require.Equal(t, 1, cooled.Skipped)
	require.Zero(t, cooled.New)
}
