package auth

import (
	"sync"
	"time"
)

// memTokenStore is a simple in-memory TokenStore used by tests of the optional
// persistence path.
type memTokenStore struct {
	mu     sync.Mutex
	tokens map[string]time.Time
}

func (m *memTokenStore) Save(token string, expiry time.Time) error {
	m.mu.Lock()
	m.tokens[token] = expiry
	m.mu.Unlock()
	return nil
}

func (m *memTokenStore) Lookup(token string) (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ex, ok := m.tokens[token]
	return ex, ok
}

func (m *memTokenStore) Delete(token string) error {
	m.mu.Lock()
	delete(m.tokens, token)
	m.mu.Unlock()
	return nil
}

func (m *memTokenStore) DeleteAll() error {
	m.mu.Lock()
	m.tokens = make(map[string]time.Time)
	m.mu.Unlock()
	return nil
}
