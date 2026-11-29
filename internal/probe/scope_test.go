package probe

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestScopeRestrictsCredentialsCancelsAndProtectsOnlyAuthorizedNodes(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 3)
		svc := New(st)
		p, err := st.Get(ctx, "node-00")
		require.NoError(t, err)
		p.RecordDiscovery("source-a", "A", time.Now())
		p.RecordDiscovery("source-b", "B", time.Now())
		require.NoError(t, st.Save(ctx, p))
		a, token, err := svc.Create(ctx, Agent{Name: "restricted", Scope: Scope{Mode: "sources", IDs: []string{"source-a"}}})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.8", ""))
		run, err := svc.Start(ctx, a.ID, []string{"node-00", "node-01"})
		require.NoError(t, err)
		require.Equal(t, 1, run.Total)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Len(t, job.Work, 1)
		require.Equal(t, "node-00", job.Work[0].Node.ID)
		a.Scope = Scope{Mode: "nodes", IDs: []string{}}
		require.NoError(t, svc.Update(ctx, a.ID, a))
		require.ErrorIs(t, svc.Report(ctx, a.ID, token, response(job, true)), ErrLease)
		run, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		require.Zero(t, run.Total)
		rows, err := svc.HealthyView(ctx, []model.Proxy{p}, a.ID)
		require.NoError(t, err)
		require.Empty(t, rows)
		protection, err := svc.CleanupProtection(ctx, []model.Proxy{p})
		require.NoError(t, err)
		require.Empty(t, protection)
		a.Scope = Scope{}
		require.NoError(t, svc.Update(ctx, a.ID, a))
		agents, err := svc.List(ctx)
		require.NoError(t, err)
		require.Equal(t, "nodes", agents[0].Scope.Mode)
	})
}

func TestSourceScopeChangesBetweenAssignmentAndReport(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 1)
		p, err := st.Get(ctx, "node-00")
		require.NoError(t, err)
		p.SourceID = "a"
		require.NoError(t, st.Save(ctx, p))
		svc := New(st)
		a, token, err := svc.Create(ctx, Agent{Name: "source", Scope: Scope{Mode: "sources", IDs: []string{"a"}}})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.9", ""))
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		p.SourceID = "b"
		require.NoError(t, st.Save(ctx, p))
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Nil(t, job.Work[0].Node)
		require.Equal(t, "out_of_scope", job.Work[0].Skip)
		require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
		require.NoError(t, st.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
			_, err := tx.Get("result/" + a.ID + "/" + p.ID)
			require.ErrorIs(t, err, store.ErrNotFound)
			return nil
		}))
	})
}
