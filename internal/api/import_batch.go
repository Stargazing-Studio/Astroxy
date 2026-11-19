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
	id := r.URL.Query().Get("batch")
	if id == "" {
		return s.store.List(r.Context(), f)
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
		if p, ok := found[id]; ok && f.Matches(p) {
			nodes = append(nodes, p)
		}
	}
	return nodes, nil
}
