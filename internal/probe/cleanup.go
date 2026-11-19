package probe

import (
	"context"
	"encoding/json"
	"errors"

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
			for _, p := range nodes {
				if protected[p.ID] {
					continue
				}
				var r Result
				err := read(tx, "result/"+a.Agent.ID+"/"+p.ID, &r)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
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
