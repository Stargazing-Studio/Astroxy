package probe

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestInterruptedRunsReachPreviouslyUncheckedNodes(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 6)
		svc := New(st)
		now := time.Now().UTC()
		svc.Now = func() time.Time { return now }
		a, token, err := svc.Create(ctx, Agent{Name: "small batches", Concurrency: 2})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		seen := map[string]bool{}
		for round := 0; round < 3; round++ {
			require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
			_, err = svc.Start(ctx, a.ID, nil)
			require.NoError(t, err)
			job, err := svc.Claim(ctx, a.ID, token)
			require.NoError(t, err)
			for _, w := range job.Work {
				require.False(t, seen[w.Ref.ID], "unfinished nodes must be scheduled before already measured nodes")
				seen[w.Ref.ID] = true
			}
			require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
			require.NoError(t, svc.Cancel(ctx, a.ID))
			now = now.Add(time.Minute)
		}
		require.Len(t, seen, 6)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Equal(t, "node-00", job.Work[0].Ref.ID, "oldest measured nodes get refreshed next")
	})
}

func TestResultsIncludeNodesAddedAfterRunAndUseCoordinatorTime(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	seed(t, st, 1)
	svc := New(st)
	now := time.Now().UTC()
	svc.Now = func() time.Time { return now }
	a, token, err := svc.Create(ctx, Agent{Name: "location"})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
	p := model.Proxy{ID: "new", Host: "new.example", Port: 80, Scheme: "http", Enabled: true, ExpiresAt: now.Add(time.Minute)}
	require.NoError(t, st.Save(ctx, p))
	results, err := svc.Results(ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, results, 2, "new eligible nodes must appear as pending before the next run")
	require.Equal(t, "pending", results[0].State)
	now = now.Add(time.Minute)
	_, rows, err := svc.Matrix(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1, "TTL uses the same coordinator clock as result freshness")
}

func TestPaceDistinguishesThroughputFromFreshResults(t *testing.T) {
	now := time.Now()
	a := Agent{Enabled: true, Status: "online", IntervalS: 300}
	r := Run{State: "running", Total: 100, Done: 10, StartedAt: now.Add(-100 * time.Second)}
	pace := runPace(r, a, now)
	require.NotNil(t, pace)
	require.EqualValues(t, 1000, pace.EstimatedTotalS)
	require.EqualValues(t, 900, pace.RemainingS)
	require.True(t, pace.CoverageLimited)
	a.Status = "offline"
	require.Nil(t, runPace(r, a, now), "an offline worker has no credible ETA")
	r.State, r.Done, r.FinishedAt = "complete", 100, now
	require.False(t, runPace(r, a, now.Add(time.Hour)).CoverageLimited, "completed duration must not grow with time")
	r.State = "cancelled"
	require.Nil(t, runPace(r, a, now))
}

func TestResultFreshnessStartsAtClaimAndLeaseEndsExactly(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	seed(t, st, 1)
	svc := New(st)
	now := time.Now().UTC()
	svc.Now = func() time.Time { return now }
	a, token, err := svc.Create(ctx, Agent{Name: "delayed report"})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	started := now
	now = now.Add(time.Minute)
	require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
	rows, err := svc.Results(ctx, a.ID)
	require.NoError(t, err)
	require.True(t, started.Equal(rows[0].CheckedAt))
	require.True(t, started.Add(ResultTTL).Equal(rows[0].ExpiresAt))
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err = svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	now = now.Add(LeaseTTL)
	require.ErrorIs(t, svc.Report(ctx, a.ID, token, response(job, true)), ErrLease)
}
