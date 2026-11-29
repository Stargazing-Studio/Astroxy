package selection

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"sync"
	"time"
)

type runtimeGroup struct {
	revision  uint64
	record    Record
	projected map[string]model.Proxy
	expires   time.Time
	inputs    map[string]string
}
type Runtime struct {
	Store  store.ProbeStore
	View   func() ViewProjector
	mu     sync.Mutex
	groups map[string]runtimeGroup
}

func (r *Runtime) Invalidate() { r.mu.Lock(); r.groups = nil; r.mu.Unlock() }

func (r *Runtime) Filter(ctx context.Context, nodes []model.Proxy, id string) ([]model.Proxy, error) {
	revision, err := store.RecordRevision(ctx, r.Store)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	cached, ok := r.groups[id]
	changed := len(cached.inputs) != len(nodes)
	if !changed {
		for _, p := range nodes {
			if cached.inputs[p.ID] != model.ConfigHashOf(p) {
				changed = true
				break
			}
		}
	}
	if !ok || changed || cached.revision != revision || !now.Before(cached.expires) {
		rec, err := (Repository{Store: r.Store}).Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if rec.Kind != "group" {
			return nil, ErrForbidden
		}
		cached = runtimeGroup{revision: revision, record: rec, expires: now.Add(time.Minute), inputs: make(map[string]string, len(nodes))}
		for _, p := range nodes {
			cached.inputs[p.ID] = model.ConfigHashOf(p)
		}
		if rec.Spec.ProbeView != "" && rec.Spec.ProbeView != "local" {
			projected, err := r.View().HealthyView(ctx, nodes, rec.Spec.ProbeView)
			if err != nil {
				return nil, err
			}
			cached.projected = make(map[string]model.Proxy, len(projected))
			for _, p := range projected {
				cached.projected[p.ID] = p
				if !p.HealthExpiresAt.IsZero() && p.HealthExpiresAt.Before(cached.expires) {
					cached.expires = p.HealthExpiresAt
				}
			}
		}
		if r.groups == nil || len(r.groups) >= 64 {
			r.groups = map[string]runtimeGroup{}
		}
		r.groups[id] = cached
	}
	out := make([]model.Proxy, 0, len(nodes))
	for _, p := range nodes {
		if !p.Enabled || p.CurrentStatus() != model.StatusHealthy || !p.HealthFresh(now) {
			continue
		}
		match := p
		if cached.projected != nil {
			var found bool
			match, found = cached.projected[p.ID]
			if !found || model.ConfigHashOf(match) != model.ConfigHashOf(p) || !match.HealthFresh(now) {
				continue
			}
		}
		if cached.record.Spec.Matches(match, now) {
			out = append(out, p)
		}
	}
	return out, nil
}
