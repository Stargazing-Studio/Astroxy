package probe

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

type exactMatrixStore struct{ store.Store }

func (s exactMatrixStore) List(context.Context, store.Filter) ([]model.Proxy, error) {
	return nil, errors.New("exact node lookup must not scan the pool")
}

func TestExactMatrixPreservesObservationAndInvalidatesDisabledNode(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 2)
		svc := New(st)
		a, token, err := svc.Create(ctx, Agent{Name: "test-region"})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "127.0.0.1"))
		_, err = svc.Start(ctx, a.ID, []string{"node-00"})
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		r := response(job, true)
		r.Results[0].Observation = &model.ProbeObservation{CheckedAt: time.Now().UTC(), DurationMS: 30,
			Steps: []model.ProbeStep{{Stage: "target", State: "failed", Target: "https://first.test", Error: "timeout", DurationMS: 20}, {Stage: "target", State: "passed", Target: "https://second.test", DurationMS: 10}}}
		require.NoError(t, svc.Report(ctx, a.ID, token, r))
		svc.Store = exactMatrixStore{st}
		_, rows, err := svc.Matrix(ctx, "node-00")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "healthy", rows[0].Results[a.ID].State)
		require.Equal(t, r.Results[0].Observation, rows[0].Results[a.ID].Observation)
		p, err := st.Get(ctx, "node-00")
		require.NoError(t, err)
		p.Enabled = false
		require.NoError(t, st.Save(ctx, p))
		_, rows, err = svc.Matrix(ctx, "node-00")
		require.NoError(t, err)
		require.Equal(t, "stale", rows[0].Results[a.ID].State)
		require.Equal(t, "node_disabled", rows[0].Results[a.ID].StaleReason)
	})
}
