package probe

import (
	"context"
	"errors"
	"sort"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type MatrixRow struct {
	NodeID   string            `json:"node_id"`
	Name     string            `json:"name"`
	Protocol string            `json:"protocol"`
	Results  map[string]Result `json:"results"`
}

func (s *Service) state(r Result, p model.Proxy, a Agent) string {
	if !a.Scope.allows(p) {
		return "stale"
	}
	if r.State == "pending" {
		return r.State
	}
	if s.staleReason(r, p, a) != "" {
		return "stale"
	}
	return r.State
}

func (s *Service) staleReason(r Result, p model.Proxy, a Agent) string {
	if !a.Scope.allows(p) {
		return "out_of_scope"
	}
	if r.State == "pending" {
		return ""
	}
	switch {
	case !a.Enabled:
		return "agent_disabled"
	case !eligibleAt(p, s.Now()):
		return "node_disabled"
	case r.ConfigHash != model.ConfigHashOf(p):
		return "node_changed"
	case r.SourceIP != a.SourceIP || a.ExpectedIP != "" && a.ExpectedIP != r.SourceIP:
		return "source_changed"
	case !r.Parameters.Equivalent(s.parameters(a)):
		return "parameters_changed"
	case !s.Now().Before(r.ExpiresAt):
		return "expired"
	default:
		return ""
	}
}

func (s *Service) Matrix(ctx context.Context, nodeID ...string) ([]Agent, []MatrixRow, error) {
	q := ResultQuery{}
	if len(nodeID) > 0 {
		q.NodeID = nodeID[0]
	}
	return s.QueryMatrix(ctx, q)
}

func (s *Service) QueryMatrix(ctx context.Context, q ResultQuery) ([]Agent, []MatrixRow, error) {
	agents, err := s.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	nodes, err := s.resultNodes(ctx, q.NodeID)
	if err != nil {
		return nil, nil, err
	}
	results := map[string]map[string]Result{}
	err = s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		consume := func(_ string, raw []byte) error {
			r, err := decodeResult(raw, q.Summary)
			if err != nil {
				return err
			}
			if results[r.NodeID] == nil {
				results[r.NodeID] = map[string]Result{}
			}
			results[r.NodeID][r.AgentID] = r
			return nil
		}
		if q.NodeID != "" {
			for _, a := range agents {
				key := "result/" + a.ID + "/" + q.NodeID
				raw, e := tx.Get(key)
				if errors.Is(e, store.ErrNotFound) {
					continue
				}
				if e != nil {
					return e
				}
				if err := consume(key, raw); err != nil {
					return err
				}
			}
			return nil
		}
		return store.WalkProbes(ctx, tx, "result/", consume)
	})
	if err != nil {
		return nil, nil, err
	}
	out := []MatrixRow{}
	for _, p := range nodes {
		if q.NodeID == "" && !eligibleAt(p, s.Now()) {
			continue
		}
		row := MatrixRow{NodeID: p.ID, Name: p.DisplayName(), Protocol: p.Scheme, Results: map[string]Result{}}
		for _, a := range agents {
			if !a.Scope.allows(p) {
				row.Results[a.ID] = Result{AgentID: a.ID, State: "skipped", Measurement: Measurement{NodeID: p.ID, Skipped: "out_of_scope"}}
				continue
			}
			if r, ok := results[p.ID][a.ID]; ok {
				row.Results[a.ID] = s.presentResult(r, p, a)
			}
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return agents, out, nil
}

func (s *Service) presentResult(r Result, p model.Proxy, a Agent) Result {
	view := model.Proxy{Scenarios: r.Scenarios}
	view.ScenarioView(s.parameters(a).Scenarios, s.Now())
	r.Scenarios = view.Scenarios
	r.Name, r.Protocol = p.DisplayName(), p.Scheme
	r.StaleReason = s.staleReason(r, p, a)
	if r.StaleReason != "" {
		r.State = "stale"
		for i := range r.Scenarios {
			r.Scenarios[i].State = "stale"
		}
	}
	return r
}
