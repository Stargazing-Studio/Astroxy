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

func TestSummaryPreservesStateAndExactDetails(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 2)
		svc := New(st)
		a, token, err := svc.Create(ctx, Agent{Name: "summary"})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		_, err = svc.Start(ctx, a.ID, []string{"node-00"})
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		r := response(job, true)
		r.Results[0].Observation = &model.ProbeObservation{CheckedAt: time.Now().UTC(), Steps: []model.ProbeStep{{Stage: "target", State: "passed", Target: "https://check.test"}}}
		require.NoError(t, svc.Report(ctx, a.ID, token, r))
		full, err := svc.Results(ctx, a.ID)
		require.NoError(t, err)
		summary, err := svc.QueryResults(ctx, a.ID, ResultQuery{Summary: true})
		require.NoError(t, err)
		require.Len(t, summary, 2)
		require.NotNil(t, full[0].Observation)
		full[0].Observation = nil
		require.Equal(t, full, summary)
		_, matrix, err := svc.QueryMatrix(ctx, ResultQuery{Summary: true})
		require.NoError(t, err)
		require.Equal(t, summary[0], matrix[0].Results[a.ID])
		svc.Store = exactMatrixStore{st}
		details, err := svc.QueryResults(ctx, a.ID, ResultQuery{NodeID: "node-00"})
		require.NoError(t, err)
		require.Len(t, details, 1)
		require.Equal(t, r.Results[0].Observation, details[0].Observation)
		pending, err := svc.QueryResults(ctx, a.ID, ResultQuery{NodeID: "node-01"})
		require.NoError(t, err)
		require.Equal(t, "pending", pending[0].State)
		require.NoError(t, st.Delete(ctx, "node-00"))
		deleted, err := svc.QueryResults(ctx, a.ID, ResultQuery{NodeID: "node-00"})
		require.NoError(t, err)
		require.Empty(t, deleted)
	})
}

type listedProbeTx struct{ store.ProbeTx }

func TestProbeWalkStreamsAndStops(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		require.NoError(t, st.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
			for _, key := range []string{"result/a/1", "result/a/2", "result/ab/1"} {
				if err := tx.Put(key, []byte(`{"value":1}`)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, st.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
			for _, reader := range []store.ProbeTx{tx, listedProbeTx{tx}} {
				seen := map[string]string{}
				require.NoError(t, store.WalkProbes(ctx, reader, "result/a/", func(k string, raw []byte) error { seen[k] = string(raw); return nil }))
				require.Equal(t, map[string]string{"result/a/1": `{"value":1}`, "result/a/2": `{"value":1}`}, seen)
				stop := errors.New("stop")
				require.ErrorIs(t, store.WalkProbes(ctx, reader, "result/a/", func(string, []byte) error { return stop }), stop)
				cancelled, cancel := context.WithCancel(ctx)
				calls := 0
				err := store.WalkProbes(cancelled, reader, "result/a/", func(string, []byte) error { calls++; cancel(); return nil })
				cancel()
				require.ErrorIs(t, err, context.Canceled)
				require.Equal(t, 1, calls)
			}
			return nil
		}))
	})
}
