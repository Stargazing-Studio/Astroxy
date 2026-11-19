package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/stretchr/testify/require"
)

func TestProbeReportAcceptsFullBatchWithDetailedFailures(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()
	for i := 0; i < probe.BatchSize; i++ {
		require.NoError(t, st.Save(ctx, model.Proxy{ID: fmt.Sprint(i), Host: "proxy.example", Port: 80, Scheme: "http", Enabled: true}))
	}
	svc := s.probes()
	a, token, err := svc.Create(ctx, probe.Agent{Name: "verbose"})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	report := probe.Report{RunID: job.RunID, LeaseID: job.LeaseID, SourceIP: job.SourceIP}
	for _, work := range job.Work {
		steps := make([]model.ProbeStep, 6)
		for i := range steps {
			steps[i] = model.ProbeStep{Stage: "target", State: "failed", Target: "https://target.example/" + strings.Repeat("x", 1900), Error: strings.Repeat("t", 1024)}
		}
		report.Results = append(report.Results, probe.Measurement{NodeID: work.Ref.ID, ConfigHash: work.Ref.Hash, Observation: &model.ProbeObservation{Steps: steps}})
	}
	raw, err := json.Marshal(report)
	require.NoError(t, err)
	require.Greater(t, len(raw), 128*1024)
	w := do(s, "POST", "/api/probe-worker/"+a.ID+"/report", token, raw)
	require.Equal(t, 204, w.Code, w.Body.String())
	rows, err := svc.Results(ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, rows, probe.BatchSize)
	require.Len(t, rows[0].Observation.Steps, 6)
}

func TestProbeReportRejectsInvalidBodyBeforeCounting(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()
	require.NoError(t, st.Save(ctx, model.Proxy{ID: "node", Host: "proxy.example", Port: 80, Scheme: "http", Enabled: true}))
	svc := s.probes()
	a, token, err := svc.Create(ctx, probe.Agent{Name: "body-validation"})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	raw, err := json.Marshal(probe.Report{RunID: job.RunID, LeaseID: job.LeaseID, SourceIP: job.SourceIP,
		Results: []probe.Measurement{{NodeID: job.Work[0].Ref.ID, ConfigHash: job.Work[0].Ref.Hash, Alive: true}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		body string
		code int
	}{
		{"multiple-json", string(raw) + `{}`, 400},
		{"oversized-first-value", `{"error":"` + strings.Repeat("x", 8<<20) + `"}`, 413},
		{"oversized-trailing-space", string(raw) + strings.Repeat(" ", 8<<20), 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := do(s, "POST", "/api/probe-worker/"+a.ID+"/report", token, []byte(tc.body))
			require.Equal(t, tc.code, w.Code, w.Body.String())
			agents, err := svc.List(ctx)
			require.NoError(t, err)
			require.Zero(t, agents[0].Run.Done)
		})
	}
	w := do(s, "POST", "/api/probe-worker/"+a.ID+"/report", token, raw)
	require.Equal(t, 204, w.Code, w.Body.String())
	agents, err := svc.List(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, agents[0].Run.Done)
}
