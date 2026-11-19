package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestRegionalFiltersApplyBeforePaginationAndExport(t *testing.T) {
	s, st, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "admin", "admin")
	ctx := context.Background()
	svc := s.probes()
	a, _, err := svc.Create(ctx, probe.Agent{Name: "A"})
	require.NoError(t, err)
	b, _, err := svc.Create(ctx, probe.Agent{Name: "B"})
	require.NoError(t, err)
	for i := 0; i < 60; i++ {
		p := model.Proxy{ID: fmt.Sprintf("node-%02d", i), Name: fmt.Sprintf("proxy-%02d", i), Host: fmt.Sprintf("proxy-%02d.example", i), Port: 8080, Scheme: "http", Enabled: true}
		require.NoError(t, st.Save(ctx, p))
		require.NoError(t, st.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
			for _, agent := range []probe.Agent{a, b} {
				state := "healthy"
				if agent.ID == b.ID && i >= 30 {
					state = "unavailable"
				}
				r := probe.Result{Measurement: probe.Measurement{NodeID: p.ID, ConfigHash: model.ConfigHashOf(p), Alive: state == "healthy"}, AgentID: agent.ID, State: state, CheckedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), Parameters: svc.Parameters}
				r.Observation = &model.ProbeObservation{Steps: []model.ProbeStep{{Stage: "target", State: "passed", Target: "https://test.example"}}}
				if i == 59 {
					r.ExpiresAt = time.Now().Add(-time.Second)
				}
				raw, err := json.Marshal(r)
				if err != nil {
					return err
				}
				if err := tx.Put("result/"+agent.ID+"/"+p.ID, raw); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	query := "agent_a=" + a.ID + "&state_a=healthy&agent_b=" + b.ID + "&state_b=unavailable&comparable=true"
	w := do(s, "GET", "/api/probes/matrix?"+query+"&page=2&size=10", token)
	require.Equal(t, 200, w.Code, w.Body.String())
	var page struct {
		Total    int
		Items    []probe.MatrixRow
		Coverage map[string]probe.Coverage
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Equal(t, 29, page.Total)
	require.Len(t, page.Items, 10)
	summary := do(s, "GET", "/api/probes/matrix?"+query+"&page=2&size=10&summary=true", token)
	require.Equal(t, 200, summary.Code)
	require.NotContains(t, summary.Body.String(), `"observation"`)
	require.Contains(t, w.Body.String(), `"observation"`)
	var summaryPage struct {
		Total    int
		Items    []probe.MatrixRow
		Coverage map[string]probe.Coverage
	}
	require.NoError(t, json.Unmarshal(summary.Body.Bytes(), &summaryPage))
	require.Equal(t, page.Total, summaryPage.Total)
	require.Equal(t, page.Coverage, summaryPage.Coverage)
	for i := range page.Items {
		for id, result := range page.Items[i].Results {
			result.Observation = nil
			page.Items[i].Results[id] = result
		}
	}
	require.Equal(t, page.Items, summaryPage.Items)
	exact := do(s, "GET", "/api/probes/"+a.ID+"/results?node_id=node-31", token)
	require.Equal(t, 200, exact.Code)
	var details struct {
		Total int
		Items []probe.Result
	}
	require.NoError(t, json.Unmarshal(exact.Body.Bytes(), &details))
	require.Equal(t, 1, details.Total)
	require.NotNil(t, details.Items[0].Observation)
	exported := do(s, "GET", "/api/probes/"+a.ID+"/results?node_id=node-31&summary=true&format=json", token)
	require.Equal(t, 200, exported.Code)
	require.Contains(t, exported.Body.String(), `"observation"`)
	require.Equal(t, "node-40", page.Items[0].NodeID)
	require.Equal(t, probe.Coverage{Total: 29, Healthy: 29}, page.Coverage[a.ID])
	require.Equal(t, probe.Coverage{Total: 29, Unavailable: 29}, page.Coverage[b.ID])
	w = do(s, "GET", "/api/probes/matrix?"+query+"&format=plain&export_agent="+a.ID+"&page=2&size=10", token)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Len(t, strings.Split(strings.TrimSpace(w.Body.String()), "\n"), 29)
	require.NotContains(t, w.Body.String(), "proxy-59")
	require.Contains(t, w.Body.String(), "proxy-30")
	w = do(s, "GET", "/api/probes/"+a.ID+"/results?format=plain&search=proxy-42&state=healthy", token)
	require.Equal(t, "http://proxy-42.example:8080#proxy-42", strings.TrimSpace(w.Body.String()))
	w = do(s, "GET", "/api/probes/"+a.ID+"/results?format=plain&search=proxy-42&state=unavailable", token)
	require.Empty(t, w.Body.String())
	w = do(s, "GET", "/api/probes/matrix?agent_a=missing&state_a=healthy", token)
	require.Equal(t, 400, w.Code)
}
