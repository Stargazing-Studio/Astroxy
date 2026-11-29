package probe

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestProbeSettingsPersistAndApplyToRuns(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 4)
		svc := New(st)
		svc.Parameters = Parameters{Targets: []string{"https://default.example/204"}, EchoURLs: []string{"https://default.example/ip"}}
		a, token, err := svc.Create(ctx, Agent{Name: "Shanghai", Controller: "https://controller.example", SourceIPURLs: []string{"https://source.example/ip"}, Targets: []string{"https://regional.example/204"}, EchoURLs: []string{}, TimeoutS: 30, Concurrency: 2})
		require.NoError(t, err)
		list, err := svc.List(ctx)
		require.NoError(t, err)
		require.Equal(t, a.Targets, list[0].Targets)
		require.NotNil(t, list[0].EchoURLs)
		require.Empty(t, list[0].EchoURLs)
		settings, err := svc.Settings(ctx, a.ID, token)
		require.NoError(t, err)
		require.Equal(t, a.SourceIPURLs, settings.SourceIPURLs)
		require.True(t, settings.Enabled)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Len(t, job.Work, 2)
		require.Equal(t, 30, job.Parameters.TimeoutS)
		require.Equal(t, a.Targets, job.Parameters.Targets)
		require.Empty(t, job.Parameters.EchoURLs)
		require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
		pending, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		a.Targets = []string{"https://new-target.example/204"}
		require.NoError(t, svc.Update(ctx, a.ID, a))
		require.ErrorIs(t, svc.Report(ctx, a.ID, token, response(pending, true)), ErrLease)
		rows, err := svc.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Equal(t, "stale", rows[0].State)
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err = svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Equal(t, a.Targets, job.Parameters.Targets)
		a.Enabled = false
		require.NoError(t, svc.Update(ctx, a.ID, a))
		settings, err = svc.Settings(ctx, a.ID, token)
		require.NoError(t, err)
		require.False(t, settings.Enabled)
		_, err = svc.Claim(ctx, a.ID, token)
		require.ErrorIs(t, err, ErrDisabled)
		a.Enabled = true
		require.NoError(t, svc.Update(ctx, a.ID, a))
		settings, err = svc.Settings(ctx, a.ID, token)
		require.NoError(t, err)
		require.True(t, settings.Enabled)
		cfg, err := svc.RotateConfig(ctx, a.ID)
		require.NoError(t, err)
		require.Equal(t, a.Controller, cfg.Controller)
		require.Equal(t, a.SourceIPURLs, cfg.SourceIPURLs)
		require.NotEqual(t, token, cfg.Token)
		_, err = svc.Settings(ctx, a.ID, token)
		require.ErrorIs(t, err, ErrUnauthorized)
		_, err = svc.Settings(ctx, a.ID, cfg.Token)
		require.NoError(t, err)
	})
}

func TestProbeParameterInheritanceAndBudget(t *testing.T) {
	svc := New(store.NewMemStore())
	svc.Parameters = Parameters{Targets: []string{"https://default.example/204"}, EchoURLs: []string{"https://default.example/ip"}}
	require.Equal(t, svc.Parameters, svc.parameters(Agent{}))
	p := svc.parameters(Agent{EchoURLs: []string{}})
	require.Empty(t, p.EchoURLs)
	require.False(t, p.Equivalent(svc.Parameters))
	p = svc.parameters(Agent{TimeoutS: 30, Targets: []string{"1", "2", "3", "4", "5", "6"}, EchoURLs: []string{"1", "2", "3", "4", "5", "6"}})
	require.Greater(t, p.budget(), LeaseTTL)
	ctx := context.Background()
	seed(t, svc.Store, 1)
	now := time.Now()
	svc.Now = func() time.Time { return now }
	a, token, err := svc.Create(ctx, Agent{Name: "slow", Targets: []string{"https://one.example/204", "https://two.example/204", "https://three.example/204", "https://four.example/204", "https://five.example/204", "https://six.example/204"}, TimeoutS: 30})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	now = now.Add(job.Parameters.budget() + time.Second)
	require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
}

func TestProbeSettingsValidation(t *testing.T) {
	for _, a := range []Agent{
		{Name: "bad", Controller: "http://remote.example"},
		{Name: "bad", Controller: "https://user:secret@controller.example"},
		{Name: "bad", SourceIPURLs: []string{"file:///etc/hosts"}},
		{Name: "bad", Targets: []string{"https://target.example/#fragment"}},
		{Name: "bad", EchoURLs: []string{"https://" + strings.Repeat("a", 2050)}},
		{Name: "bad", TimeoutS: 31}, {Name: "bad", Concurrency: 9}, {Name: "bad", Concurrency: -1},
	} {
		require.Error(t, ValidateAgent(a))
	}
	require.NoError(t, ValidateAgent(Agent{Name: "valid", Controller: "http://127.0.0.1:8080", TimeoutS: 30, Concurrency: 8}))
}

func TestResponseConditionChangesInvalidateResults(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 1)
		svc := New(st)
		a, token, err := svc.Create(ctx, Agent{Name: "conditions", CheckTargets: []model.ProbeTarget{{URL: "https://check.example/content", Status: 200, BodyContains: "expected"}}})
		require.NoError(t, err)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Equal(t, a.CheckTargets, job.Parameters.CheckTargets)
		require.Equal(t, []string{"https://check.example/content"}, job.Parameters.Targets)
		require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
		a.CheckTargets[0].BodyContains = "changed"
		require.NoError(t, svc.Update(ctx, a.ID, a))
		results, err := svc.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Equal(t, "parameters_changed", results[0].StaleReason)
	})
}
