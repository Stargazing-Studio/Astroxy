package probe

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestSkippedReportKeepsEvidenceAndDoesNotCountAsFailed(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 1)
		svc := New(st)
		a, token, err := svc.Create(ctx, Agent{Name: "test"})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "127.0.0.1"))
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		report := response(job, false)
		report.Results[0].Skipped = "policy_blocked"
		report.Results[0].Observation = &model.ProbeObservation{CheckedAt: time.Now().UTC(), Skipped: "engine_unavailable"}
		require.Error(t, svc.Report(ctx, a.ID, token, report))
		report.Results[0].Observation.Skipped = "policy_blocked"
		require.NoError(t, svc.Report(ctx, a.ID, token, report))
		_, rows, err := svc.Matrix(ctx, "node-00")
		require.NoError(t, err)
		require.Equal(t, "skipped", rows[0].Results[a.ID].State)
		require.Equal(t, report.Results[0].Observation, rows[0].Results[a.ID].Observation)
		p, err := st.Get(ctx, "node-00")
		require.NoError(t, err)
		require.True(t, p.LastCheck.IsZero())
		require.Zero(t, p.FailureCount)
	})
}
