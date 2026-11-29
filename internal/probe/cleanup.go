package probe

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// CleanupProtection retains nodes without a current failure at every enabled location.
func (s *Service) CleanupProtection(ctx context.Context, nodes []model.Proxy) (map[string]bool, error) {
	protected := map[string]bool{}
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		raws, err := tx.List("agent/")
		if err != nil {
			return err
		}
		for _, raw := range raws {
			var a identity
			if err := json.Unmarshal(raw, &a); err != nil {
				return err
			}
			if !a.Agent.Enabled {
				continue
			}
			participation, _ := s.cleanupParticipation(a.Agent)
			for _, p := range nodes {
				if !a.Agent.Scope.allows(p) {
					continue
				}
				if protected[p.ID] {
					continue
				}
				var r Result
				err := read(tx, "result/"+a.Agent.ID+"/"+p.ID, &r)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				if participation == "grace_expired" && (err != nil || s.state(r, p, a.Agent) != "healthy") {
					continue
				}
				if err != nil || s.state(r, p, a.Agent) != "unavailable" || r.CheckedAt.Before(p.ProbeFailureSince) {
					protected[p.ID] = true
				}
			}
		}
		return nil
	})
	return protected, err
}

func (s *Service) cleanupParticipation(a Agent) (string, *time.Time) {
	if !a.Enabled {
		return "disabled", nil
	}
	if s.OfflineCleanupGrace <= 0 {
		return "strict", nil
	}
	if !a.LastSeen.IsZero() && s.Now().Sub(a.LastSeen) < 45*time.Second {
		return "online", nil
	}
	since := a.LastSeen
	if a.EnabledSince.After(since) {
		since = a.EnabledSince
	}
	if since.IsZero() {
		return "awaiting_heartbeat", nil
	}
	until := since.Add(s.OfflineCleanupGrace)
	if !s.Now().Before(until) {
		return "grace_expired", &until
	}
	return "grace", &until
}
