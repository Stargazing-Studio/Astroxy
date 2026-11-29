package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestScenarioConfigurationAndFreshSubscriptionFilter(t *testing.T) {
	s, st, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	plan := model.ScenarioTemplate{Name: "business", URL: "https://business.example/check", Kind: "http", SuccessStatus: 200, SuccessText: "ready", TimeoutSeconds: 5, TTLSeconds: 900}
	body, _ := json.Marshal(map[string]any{"scenarios": []model.ScenarioTemplate{plan}})
	w := do(s, "PUT", "/api/config", token, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, []model.ScenarioTemplate{plan}, s.cfg.Checker.Scenarios)
	for i, state := range []string{"success", "auth_required"} {
		p := model.Proxy{ID: []string{"good", "auth"}[i], Host: "proxy.example", Port: 8000 + i, Scheme: "http", Enabled: true, Alive: true, LastCheck: time.Now(), Scenarios: []model.ScenarioResult{{Template: plan, State: state, ExpiresAt: time.Now().Add(time.Minute)}}}
		require.NoError(t, st.Save(context.Background(), p))
	}
	w = do(s, "GET", "/api/distribute?count=10&scenario=business", token, nil)
	require.Equal(t, 200, w.Code, w.Body.String())
	var result struct {
		Nodes []nodeDTO `json:"nodes"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Nodes, 1)
	require.Equal(t, "good", result.Nodes[0].ID)
	plan.SuccessText = "changed"
	body, _ = json.Marshal(map[string]any{"scenarios": []model.ScenarioTemplate{plan}})
	require.Equal(t, 200, do(s, "PUT", "/api/config", token, body).Code)
	w = do(s, "GET", "/api/distribute?count=10&scenario=business", token, nil)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Empty(t, result.Nodes)
	w = do(s, "GET", "/api/nodes/good", token, nil)
	require.Contains(t, w.Body.String(), `"state":"stale"`)
}

func TestScenarioAnonymityFilteringUsesCurrentEvidence(t *testing.T) {
	s, st, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	plan := model.ScenarioTemplate{Name: "echo", URL: "https://echo.example", Kind: "request_echo", TimeoutSeconds: 1, TTLSeconds: 60}
	p := model.Proxy{ID: "echo", Host: "proxy.example", Port: 8080, Scheme: "http", Enabled: true, Alive: true, LastCheck: time.Now(), Anonymity: model.AnonymityElite, AnonymityEvidence: "request-echo", AnonymityValidUntil: time.Now().Add(time.Minute), Scenarios: []model.ScenarioResult{{Template: plan, State: "success", Anonymity: model.AnonymityElite, ExpiresAt: time.Now().Add(time.Minute)}}}
	require.NoError(t, st.Save(context.Background(), p))
	w := do(s, "GET", "/api/nodes?anonymity=elite", token, nil)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"total":0`)
	w = do(s, "GET", "/api/nodes?anonymity=unknown", token, nil)
	require.Contains(t, w.Body.String(), `"total":1`)
	w = do(s, "GET", "/api/nodes/export?anonymity=unknown", token, nil)
	require.Contains(t, w.Body.String(), ",unknown,")
	viewer, _ := issueTestSession(t, s, auth, "reader", "viewer")
	body, _ := json.Marshal(map[string]any{"scenarios": []model.ScenarioTemplate{plan}})
	require.Equal(t, 403, do(s, "PUT", "/api/config", viewer, body).Code)
	require.Equal(t, 200, do(s, "PUT", "/api/config", token, body).Code)
	w = do(s, "GET", "/api/nodes?anonymity=elite", token, nil)
	require.Contains(t, w.Body.String(), `"total":1`)
	w = do(s, "GET", "/api/sub/meta", token, nil)
	require.Contains(t, w.Body.String(), `"scenarios":["echo"]`)
}
