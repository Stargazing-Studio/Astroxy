package store

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// memStore is an in-memory Store used by tests and benchmarks. It is fully
// concurrent-safe and implements the same interface as bboltStore.
type memStore struct {
	mu                 sync.RWMutex
	proxies            map[string]model.Proxy
	sources            map[string]Source
	users              map[string]User
	sourcesInitialized bool
	probes             map[string]json.RawMessage
	retired            map[string]Retirement
}

var _ Store = (*memStore)(nil)

// NewMemStore returns a new in-memory store.
func NewMemStore() Store {
	return &memStore{
		proxies: make(map[string]model.Proxy),
		sources: make(map[string]Source),
		users:   make(map[string]User),
	}
}

// Save upserts a single proxy.
func (s *memStore) Save(_ context.Context, p model.Proxy) error {
	if p.ID == "" {
		return ErrEmptyProxyID
	}
	s.mu.Lock()
	s.proxies[p.ID] = p
	s.mu.Unlock()
	return nil
}

// BulkSave upserts many proxies.
func (s *memStore) BulkSave(_ context.Context, ps []model.Proxy) error {
	for _, p := range ps {
		if p.ID == "" {
			return ErrEmptyProxyID
		}
	}
	s.mu.Lock()
	for _, p := range ps {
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
		if !IsStale(p, before) {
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

// Backup writes a JSON snapshot of the in-memory state to w. It is the memStore
// counterpart to sqlStore.Backup and round-trips through memStore.Restore; both
// emit the shared storeSnapshot envelope so snapshots are portable across the
// mem and SQL backends. memStore holds no sessions, so the sessions field is
// omitted.
func (s *memStore) Backup(_ context.Context, w io.Writer) error {
	s.mu.RLock()
	snap := storeSnapshot{
		Format:  snapshotFormat,
		Version: snapshotVersion,
		Proxies: make(map[string]model.Proxy, len(s.proxies)),
		Sources: make(map[string]Source, len(s.sources)),
		Users:   make(map[string]User, len(s.users)),
	}
	for k, v := range s.proxies {
		snap.Proxies[k] = v
	}
	for k, v := range s.sources {
		snap.Sources[k] = v
	}
	for k, v := range s.users {
		snap.Users[k] = v
	}
	snap.Retired = map[string]Retirement{}
	for k, v := range s.retired {
		snap.Retired[k] = v
	}
	snap.Probes = map[string]json.RawMessage{}
	for k, v := range s.probes {
		snap.Probes[k] = append(json.RawMessage(nil), v...)
	}
	s.mu.RUnlock()

	enc := json.NewEncoder(w)
	return enc.Encode(snap)
}

// Restore replaces the in-memory state from a JSON snapshot produced by
// Backup. The snapshot envelope and key/record consistency are validated by
// decodeSnapshot BEFORE the write lock is taken, so an unrelated or corrupt
// document returns an error and leaves the existing state intact. A valid swap
// happens under the write lock so concurrent readers observe the new state
// atomically. Sessions carried by an SQL snapshot are ignored — memStore has no
// session storage.
func (s *memStore) Restore(ctx context.Context, r io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	snap, err := decodeSnapshot(r)
	if err != nil {
		return fmt.Errorf("decode memStore snapshot: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.proxies = snap.Proxies
	s.sources = snap.Sources
	s.sourcesInitialized = true
	s.users = snap.Users
	s.probes = snap.Probes
	s.retired = snap.Retired
	return nil
}

// --- Source CRUD (mem) -----------------------------------------------------

func (s *memStore) InitSources(_ context.Context, sources []Source) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sourcesInitialized {
		return nil
	}
	if len(s.sources) == 0 {
		for _, src := range sources {
			if src.ID == "" {
				return ErrEmptySourceID
			}
		}
		for _, src := range sources {
			s.sources[src.ID] = src
		}
	}
	s.sourcesInitialized = true
	return nil
}

// SaveSource upserts a source record.
func (s *memStore) SaveSource(_ context.Context, src Source) error {
	if src.ID == "" {
		return ErrEmptySourceID
	}
	s.mu.Lock()
	s.sources[src.ID] = src
	s.mu.Unlock()
	return nil
}

func (s *memStore) UpdateSource(_ context.Context, id string, update func(*Source) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.sources[id]
	if !ok {
		return ErrSourceNotFound
	}
	oldName := src.Name
	if err := update(&src); err != nil {
		return err
	}
	if src.ID == "" {
		return ErrEmptySourceID
	}
	if _, exists := s.sources[src.ID]; src.ID != id && exists {
		return ErrSourceConflict
	}
	if src.ID != id || src.Name != oldName {
		for key, proxy := range s.proxies {
			if proxy.SourceID == id {
				proxy.SourceID, proxy.Source = src.ID, src.Name
				s.proxies[key] = proxy
			}
		}
	}
	s.sources[src.ID] = src
	if src.ID != id {
		delete(s.sources, id)
	}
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

// --- User CRUD (mem, C9 RBAC) ----------------------------------------------

// SaveUser upserts a user record keyed by ID. Usernames are unique: a save
// that would point a second ID at an already-claimed username fails with
// ErrUsernameTaken. Same-ID/same-username updates are allowed.
func (s *memStore) SaveUser(_ context.Context, u User) error {
	if u.ID == "" {
		return ErrEmptyUserID
	}
	if u.Username == "" {
		return ErrEmptyUsername
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, existing := range s.users {
		if existing.Username == u.Username && id != u.ID {
			return ErrUsernameTaken
		}
	}
	s.users[u.ID] = cloneUser(u)
	return nil
}

// GetUser reads a single user by ID.
func (s *memStore) GetUser(_ context.Context, id string) (User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[id]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return cloneUser(u), nil
}

// GetUserByUsername scans for the user with the given username.
func (s *memStore) GetUserByUsername(_ context.Context, username string) (User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.users {
		if u.Username == username {
			return cloneUser(u), nil
		}
	}
	return User{}, ErrUserNotFound
}

// ListUsers returns all users sorted by ID for determinism.
func (s *memStore) ListUsers(_ context.Context) ([]User, error) {
	s.mu.RLock()
	out := make([]User, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, cloneUser(u))
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DeleteUser removes a user by ID. Missing keys are a no-op.
func (s *memStore) DeleteUser(_ context.Context, id string) error {
	s.mu.Lock()
	delete(s.users, id)
	s.mu.Unlock()
	return nil
}
