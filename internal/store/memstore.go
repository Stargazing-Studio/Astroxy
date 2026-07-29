package store

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/proxypool/proxypool/internal/model"
)

// memStore is an in-memory Store used by tests and benchmarks. It is fully
// concurrent-safe and implements the same interface as bboltStore.
type memStore struct {
	mu      sync.RWMutex
	proxies map[string]model.Proxy
}

// NewMemStore returns a new in-memory store.
func NewMemStore() Store {
	return &memStore{proxies: make(map[string]model.Proxy)}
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

// Close is a no-op for the memory store.
func (s *memStore) Close() error { return nil }

// Compile-time interface checks.
var (
	_ Store = (*bboltStore)(nil)
	_ Store = (*memStore)(nil)
)
