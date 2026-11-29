package model

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestScenarioValidationAndFreshView(t *testing.T) {
	plan := ScenarioTemplate{Name: "app", URL: "https://app.example/check", Kind: "http", TimeoutSeconds: 5, TTLSeconds: 900}
	require.NoError(t, ValidateScenarios([]ScenarioTemplate{plan}))
	for _, mutate := range []func(*ScenarioTemplate){func(p *ScenarioTemplate) { p.URL = "http://user:secret@app.example" }, func(p *ScenarioTemplate) { p.TimeoutSeconds = 16 }, func(p *ScenarioTemplate) { p.TTLSeconds = 0 }, func(p *ScenarioTemplate) { p.SuccessStatus = 403 }, func(p *ScenarioTemplate) { p.Kind = "request_echo"; p.URL = "http://echo.example" }} {
		copy := plan
		mutate(&copy)
		require.Error(t, ValidateScenarios([]ScenarioTemplate{copy}))
	}
	now := time.Now()
	p := Proxy{Scenarios: []ScenarioResult{{Template: plan, State: "success", ExpiresAt: now.Add(time.Minute)}}}
	copy := p
	changed := plan
	changed.SuccessText = "new condition"
	copy.ScenarioView([]ScenarioTemplate{changed}, now)
	require.Equal(t, "stale", copy.Scenarios[0].State)
	require.Equal(t, "success", p.Scenarios[0].State)
	require.True(t, p.HasScenario("app", now))
	p.ScenarioView([]ScenarioTemplate{plan}, now.Add(time.Hour))
	require.Equal(t, "expired", p.Scenarios[0].State)
	require.False(t, p.HasScenario("app", now))
}
