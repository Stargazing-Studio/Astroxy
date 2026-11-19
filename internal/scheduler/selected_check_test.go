package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestSelectedCheckPreservesScopeAndCountsSkipped(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(map[bool]string{false: "batch", true: "streaming"}[streaming], func(t *testing.T) {
			ctx := context.Background()
			st := store.NewMemStore()
			ps := nodes(3)
			ps[1].Enabled = false
			require.NoError(t, st.BulkSave(ctx, ps))
			var checker Checker = &fakeChecker{markAllAlive: true}
			if streaming {
				checker = &fakeProgressChecker{markAlive: true, batchSize: 1}
			}
			s := New(nil, checker, st, Config{})
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			id, err := s.TriggerCheckNodes(cancelled, []string{ps[0].ID, ps[1].ID, "missing", ps[0].ID})
			require.NoError(t, err)
			require.Eventually(t, func() bool { return !s.IsRunning() }, time.Second, time.Millisecond)
			result, found := s.CheckJob(id)
			require.True(t, found)
			require.Equal(t, CheckStatus{JobID: id, Done: 3, Total: 3, Healthy: 1, Persisted: 1, Skipped: 2}, result)
			untouched, err := st.Get(ctx, ps[2].ID)
			require.NoError(t, err)
			require.Equal(t, ps[2], untouched)
		})
	}
}

func TestActiveCheckOnlyReusedForSameSelection(t *testing.T) {
	s := New(nil, nil, store.NewMemStore(), Config{})
	s.activeJob = "running"
	s.activeCheckIDs = []string{"a", "b"}
	id, err := s.TriggerCheckNodes(context.Background(), []string{"b", "a", "b"})
	require.ErrorIs(t, err, ErrAlreadyRunning)
	require.Equal(t, "running", id)
	_, err = s.TriggerCheckNodes(context.Background(), []string{"c"})
	require.ErrorIs(t, err, ErrDifferentCheckScope)
	_, err = s.TriggerCheck(context.Background())
	require.ErrorIs(t, err, ErrDifferentCheckScope)
}
