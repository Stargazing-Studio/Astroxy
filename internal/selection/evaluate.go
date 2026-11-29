package selection

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"time"
)

type ViewProjector interface {
	HealthyView(context.Context, []model.Proxy, string) ([]model.Proxy, error)
}

func Evaluate(ctx context.Context, nodes []model.Proxy, spec model.SelectionSpec, view ViewProjector, healthyOnly bool, now time.Time) ([]model.Proxy, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if spec.ProbeView != "" && spec.ProbeView != "local" {
		projected, err := view.HealthyView(ctx, nodes, spec.ProbeView)
		if err != nil {
			return nil, err
		}
		nodes = projected
		healthyOnly = true
	}
	out := make([]model.Proxy, 0, len(nodes))
	for _, p := range nodes {
		if healthyOnly && (!p.Enabled || p.CurrentStatus() == model.StatusBlacklisted || p.CurrentStatus() == model.StatusDisabled || !p.HealthFresh(now)) {
			continue
		}
		if spec.Matches(p, now) {
			out = append(out, p)
		}
	}
	return out, nil
}
