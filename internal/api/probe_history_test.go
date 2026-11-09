package api

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestProbeWritebackPreservesInterleavedHistory(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	start := time.Unix(1_700_000_000, 0)
	snapshot := model.Proxy{ID: "node", Host: "example.test", Port: 8080, Scheme: model.SchemeHTTP, Enabled: true}
	require.NoError(t, st.Save(ctx, snapshot))
	s := New(st, nil, &config.Config{Scheduler: config.SchedulerConfig{CheckIntervalS: 60}}, "")
	var lastSuccess, lastFailure, lastSeen time.Time
	for i, alive := range []bool{false, true, false, false} {
		probed := snapshot
		probed.Alive, probed.LastCheck = alive, start.Add(time.Duration(i)*time.Second)
		if alive {
			lastSuccess, lastSeen = probed.LastCheck, probed.LastCheck
			probed.LastSeen = lastSeen
		} else {
			lastFailure = probed.LastCheck
		}
		got, err := s.persistProbe(ctx, probed)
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
	snapshot.LastCheck = start.Add(-time.Second)
	unchanged, err := s.persistProbe(ctx, snapshot)
	require.NoError(t, err)
	require.Equal(t, got, unchanged)
}

func TestProbeWritebackKeepsLaterOutcomeTimestamp(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	for _, alive := range []bool{false, true} {
		cur := model.Proxy{Enabled: true, LastCheck: start, LastSuccessAt: start.Add(2 * time.Second), LastFailureAt: start.Add(2 * time.Second)}
		probed := model.Proxy{Alive: alive, LastCheck: start.Add(time.Second)}
		got := mergeProbeInto(cur, probed)
		require.Equal(t, cur.LastSuccessAt, got.LastSuccessAt)
		require.Equal(t, cur.LastFailureAt, got.LastFailureAt)
		require.Equal(t, probed.LastCheck, got.LastCheck)
	}
}
