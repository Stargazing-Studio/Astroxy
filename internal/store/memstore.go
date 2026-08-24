package store

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// memStore is an in-memory Store used by tests and benchmarks. It is fully
// concurrent-safe and implements the same interface as bboltStore.
type memStore struct {
	mu      sync.RWMutex
	proxies map[string]model.Proxy
	sources map[string]Source
}

// NewMemStore returns a new in-memory store.
func NewMemStore() Store {
	return &memStore{
		proxies: make(map[string]model.Proxy),
		sources: make(map[string]Source),
	}
}

// Save upserts a single proxy.
func (s *memStore) Save(_ context.Context, p model.Proxy) error {
	if p.ID == "" {
		return fmt.Errorf("proxy has empty ID")
	}
	s.mu.Lock()
	s.proxies[p.ID] = p
	s.mu.Unlock()
	return nil
}

// BulkSave upserts many proxies.
func (s *memStore) BulkSave(_ context.Context, ps []model.Proxy) error {
	s.mu.Lock()
	for _, p := range ps {
		if p.ID == "" {
			s.mu.Unlock()
			return fmt.Errorf("proxy has empty ID")
		}
		s.proxies[p.ID] = p
	}
	s.mu.Unlock()
	return nil
}

// Get reads a single proxy by ID.
func (s *memStore) Get(_ context.Context, id string) (model.Proxy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.proxies[id]
	if !ok {
		return model.Proxy{}, ErrNotFound
	}
	return p, nil
}

// List returns all proxies matching the filter, sorted by ID.
func (s *memStore) List(_ context.Context, f Filter) ([]model.Proxy, error) {
	s.mu.RLock()
	out := make([]model.Proxy, 0, len(s.proxies))
	for _, p := range s.proxies {
		if matches(p, f) {
			out = append(out, p)
		}
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Delete removes a proxy by ID.
func (s *memStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	delete(s.proxies, id)
	s.mu.Unlock()
	return nil
}

// DeleteStale removes every expired proxy (ExpiresAt non-zero and before the
// cutoff), except manually-added nodes (Source == "manual"), which never
// expire. Returns the count of removed proxies.
func (s *memStore) DeleteStale(_ context.Context, before time.Time) (int, error) {
	removed := 0
	s.mu.Lock()
	for id, p := range s.proxies {
		if p.Source == "manual" {
			continue
		}
		if p.ExpiresAt.IsZero() {
			continue
		}
		if !p.ExpiresAt.Before(before) {
			continue
		}
		delete(s.proxies, id)
		removed++
	}
	s.mu.Unlock()
	return removed, nil
}

// Close is a no-op for the memory store.
func (s *memStore) Close() error { return nil }

// --- Source CRUD (mem) -----------------------------------------------------

// SaveSource upserts a source record.
func (s *memStore) SaveSource(_ context.Context, src Source) error {
	if src.ID == "" {
		return fmt.Errorf("source has empty ID")
	}
	s.mu.Lock()
	s.sources[src.ID] = src
	s.mu.Unlock()
	return nil
}

// GetSource reads a single source by ID.
func (s *memStore) GetSource(_ context.Context, id string) (Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src, ok := s.sources[id]
	if !ok {
		return Source{}, ErrSourceNotFound
	}
	return src, nil
}

// ListSources returns all sources sorted by ID.
func (s *memStore) ListSources(_ context.Context) ([]Source, error) {
	s.mu.RLock()
	out := make([]Source, 0, len(s.sources))
	for _, src := range s.sources {
		out = append(out, src)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DeleteSource removes a source by ID.
func (s *memStore) DeleteSource(_ context.Context, id string) error {
	s.mu.Lock()
	delete(s.sources, id)
	s.mu.Unlock()
	return nil
}

// Compile-time interface checks.
var (
	_ Store = (*bboltStore)(nil)
	_ Store = (*memStore)(nil)
)
