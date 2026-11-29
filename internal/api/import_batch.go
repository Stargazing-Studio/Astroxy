package api

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/google/uuid"
)

var errImportBatchGone = errors.New("import batch unavailable or expired; open the full node list to find the imported nodes")

type importBatch struct {
	ids     []string
	created time.Time
}

type importBatchCache struct {
	mu    sync.Mutex
	items map[string]importBatch
}

func (c *importBatchCache) add(ids []string, now time.Time) string {
	if len(ids) == 0 {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[string]importBatch)
	}
	for key, batch := range c.items {
		if !now.Before(batch.created.Add(24 * time.Hour)) {
			delete(c.items, key)
		}
	}
	if len(c.items) >= 32 {
		oldest := ""
		for key, batch := range c.items {
			if oldest == "" || batch.created.Before(c.items[oldest].created) {
				oldest = key
			}
		}
		delete(c.items, oldest)
	}
	id := uuid.NewString()
	c.items[id] = importBatch{ids: append([]string(nil), ids...), created: now}
	return id
}

func (c *importBatchCache) get(id string, now time.Time) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	batch, ok := c.items[id]
	if !ok || !now.Before(batch.created.Add(24*time.Hour)) {
		delete(c.items, id)
		return nil, errImportBatchGone
	}
	return append([]string(nil), batch.ids...), nil
}

func (s *Server) listNodeSelection(r *http.Request, f store.Filter) ([]model.Proxy, error) {
	rec, err := s.requestSelection(r)
	if err != nil {
		return nil, err
	}
	remote := rec != nil && rec.Spec.ProbeView != "" && rec.Spec.ProbeView != "local"
	query := f
	query.Anonymity = ""
	s.cfgMu.RLock()
	plans := append([]model.ScenarioTemplate(nil), s.cfg.Checker.Scenarios...)
	s.cfgMu.RUnlock()
	filter := func(nodes []model.Proxy) []model.Proxy {
		out := nodes[:0]
		for _, p := range nodes {
			if !remote {
				p.ScenarioView(plans, s.nowT())
			}
			if f.Matches(p) {
				out = append(out, p)
			}
		}
		return filterCapabilityEngine(out, r.URL.Query().Get("capability"), s.engine)
	}
	apply := func(nodes []model.Proxy) ([]model.Proxy, error) {
		selected, err := s.applySelection(r, nodes)
		if err != nil {
			return nil, err
		}
		return filter(selected), nil
	}
	if r.URL.Query().Get("selection_id") != "" {
		query = store.Filter{}
	}
	id := r.URL.Query().Get("batch")
	if id == "" {
		nodes, err := s.store.List(r.Context(), query)
		if err != nil {
			return nil, err
		}
		return apply(nodes)
	}
	ids, err := s.importBatches.get(id, s.nowT())
	if err != nil {
		return nil, err
	}
	found, err := store.GetMany(r.Context(), s.store, ids)
	if err != nil {
		return nil, err
	}
	nodes := make([]model.Proxy, 0, len(found))
	for _, id := range ids {
		if p, ok := found[id]; ok {
			nodes = append(nodes, p)
		}
	}
	return apply(nodes)
}
