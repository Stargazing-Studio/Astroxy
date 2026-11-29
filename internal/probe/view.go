package probe

import (
	"context"
	"errors"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// HealthyView projects fresh observations without changing stored local health.
func (s *Service) HealthyView(ctx context.Context, nodes []model.Proxy, id string) ([]model.Proxy, error) {
	out := make([]model.Proxy, 0, len(nodes))
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		var a identity
		if err := read(tx, "agent/"+id, &a); err != nil {
			return err
		}
		if !a.Agent.Enabled {
			return ErrDisabled
		}
		for _, p := range nodes {
			var result Result
			err := read(tx, "result/"+id+"/"+p.ID, &result)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if s.state(result, p, a.Agent) != "healthy" {
				continue
			}
			if p.EgressIP != result.EgressIP {
				p.Country, p.CountryName, p.Region = "", "", ""
				p.IPQualityScore, p.ASN = 0, 0
				p.IPQualityType, p.IPQualityStatus, p.ASOrg = "unknown", "unknown", ""
			}
			p.Alive, p.Status = true, model.StatusHealthy
			p.Stability = nil
			p.Scenarios = result.Scenarios
			p.Anonymity, p.AnonymityEvidence, p.AnonymityValidUntil = model.AnonymityUnknown, "", result.CheckedAt
			p.ScenarioView(s.parameters(a.Agent).Scenarios, s.Now())
			p.LastCheck, p.HealthExpiresAt = result.CheckedAt, result.ExpiresAt
			p.LatencyMs, p.EgressIP = result.LatencyMs, result.EgressIP
			p.LatestError = ""
			out = append(out, p)
		}
		return nil
	})
	return out, err
}
