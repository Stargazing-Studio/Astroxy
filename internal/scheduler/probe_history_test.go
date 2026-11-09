package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestCheckWritebackPreservesInterleavedHistory(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	clock := newFakeClock()
	snapshot := model.Proxy{ID: "node", Host: "example.test", Port: 8080, Scheme: model.SchemeHTTP, Enabled: true}
	require.NoError(t, st.Save(ctx, snapshot))
	s := New(nil, &fakeChecker{}, st, Config{CheckInterval: time.Minute}, WithClock(clock))
	var lastSuccess, lastFailure, lastSeen time.Time
	for i, alive := range []bool{false, true, false, false} {
		clock.tick()
		checked := snapshot
		checked.Alive, checked.LastCheck = alive, clock.Now()
		if alive {
			lastSuccess, lastSeen = checked.LastCheck, checked.LastCheck
			checked.LastSeen = lastSeen
		} else {
			lastFailure = checked.LastCheck
		}
		s.finishCheck(&checked)
		require.NoError(t, s.persistCheckedBatch(ctx, []model.Proxy{checked}))
		got, err := st.Get(ctx, snapshot.ID)
		require.NoError(t, err)
		require.Equal(t, lastSuccess, got.LastSuccessAt, "result %d", i)
		require.Equal(t, lastFailure, got.LastFailureAt, "result %d", i)
		require.Equal(t, lastSeen, got.LastSeen, "result %d", i)
	}
	got, err := st.Get(ctx, snapshot.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, got.SuccessCount)
	require.EqualValues(t, 3, got.FailureCount)
	require.Equal(t, 2, got.ProbeFailureStreak)
	require.Equal(t, got.LastCheck.Add(4*time.Minute), got.NextCheckAt)
	require.NoError(t, s.persistCheckedBatch(ctx, []model.Proxy{snapshot}))
	unchanged, err := st.Get(ctx, snapshot.ID)
	require.NoError(t, err)
	require.Equal(t, got, unchanged)
}
