package probe

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestScenarioAssignmentReportAndExpiry(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 1)
		svc := New(st)
		plan := model.ScenarioTemplate{Name: "business", URL: "https://business.example/check", Kind: "http", TimeoutSeconds: 2, TTLSeconds: 60}
		svc.Parameters.Scenarios = []model.ScenarioTemplate{plan}
		a, token, err := svc.Create(ctx, Agent{Name: "Tokyo", Enabled: true})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "127.0.0.1"))
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Equal(t, []model.ScenarioTemplate{plan}, job.Parameters.Scenarios)
		r := response(job, true)
		r.Results[0].Scenarios = []model.ScenarioResult{{Template: plan, State: "auth_required", StatusCode: 401, ExpiresAt: time.Now().Add(365 * 24 * time.Hour)}}
		bad := r
		bad.Results = append([]Measurement(nil), r.Results...)
		bad.Results[0].Scenarios = []model.ScenarioResult{{Template: plan, State: "made-up"}}
		require.Error(t, svc.Report(ctx, a.ID, token, bad))
		require.NoError(t, svc.Report(ctx, a.ID, token, r))
		results, err := svc.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Equal(t, "auth_required", results[0].Scenarios[0].State)
		require.WithinDuration(t, time.Now().Add(time.Minute), results[0].Scenarios[0].ExpiresAt, 3*time.Second)
		a.Scenarios = []model.ScenarioTemplate{}
		err = svc.Update(ctx, a.ID, a)
		require.NoError(t, err)
		results, err = svc.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Equal(t, "stale", results[0].Scenarios[0].State)
	})
}

func TestScenarioRemoteViewKeepsOnlyRemoteAnonymity(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	seed(t, st, 1)
	svc := New(st)
	plan := model.ScenarioTemplate{Name: "echo", URL: "https://echo.example", Kind: "request_echo", TimeoutSeconds: 1, TTLSeconds: 60}
	svc.Parameters.Scenarios = []model.ScenarioTemplate{plan}
	a, token, err := svc.Create(ctx, Agent{Name: "remote"})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "127.0.0.1"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	r := response(job, true)
	r.Results[0].Scenarios = []model.ScenarioResult{{Template: plan, State: "success", StatusCode: 200, Anonymity: model.AnonymityElite}}
	require.NoError(t, svc.Report(ctx, a.ID, token, r))
	p, err := st.Get(ctx, "node-00")
	require.NoError(t, err)
	view, err := svc.HealthyView(ctx, []model.Proxy{p}, a.ID)
	require.NoError(t, err)
	require.Len(t, view, 1)
	require.Equal(t, model.AnonymityElite, view[0].AnonymityOrUnknown())
	clock := svc.Now()
	svc.Now = func() time.Time { return clock.Add(61 * time.Second) }
	view, err = svc.HealthyView(ctx, []model.Proxy{p}, a.ID)
	require.NoError(t, err)
	require.Len(t, view, 1)
	require.Equal(t, model.AnonymityUnknown, view[0].AnonymityOrUnknown())
	require.Equal(t, "expired", view[0].Scenarios[0].State)
}
