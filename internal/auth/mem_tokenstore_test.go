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

// memSessionStore is an in-memory TokenStore that ALSO implements SessionStore,
// so tests can exercise the full-session persistence fallback path in
// SessionFor (the bbolt adapter does this in production). It carries the full
// SessionInfo (identity + expiry) per token.
type memSessionStore struct {
	mu       sync.Mutex
	sessions map[string]SessionInfo
}

func (m *memSessionStore) Save(token string, expiry time.Time) error {
	m.mu.Lock()
	if m.sessions == nil {
		m.sessions = map[string]SessionInfo{}
	}
	m.sessions[token] = SessionInfo{Expiry: expiry}
	m.mu.Unlock()
	return nil
}

func (m *memSessionStore) Lookup(token string) (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.sessions[token]
	return info.Expiry, ok
}

func (m *memSessionStore) Delete(token string) error {
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
	return nil
}

func (m *memSessionStore) DeleteAll() error {
	m.mu.Lock()
	m.sessions = make(map[string]SessionInfo)
	m.mu.Unlock()
	return nil
}

func (m *memSessionStore) SaveSession(token string, info SessionInfo) error {
	m.mu.Lock()
	if m.sessions == nil {
		m.sessions = map[string]SessionInfo{}
	}
	m.sessions[token] = info
	m.mu.Unlock()
	return nil
}

func (m *memSessionStore) LookupSession(token string) (SessionInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.sessions[token]
	return info, ok
}

func (m *memSessionStore) DeleteSession(token string) error {
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
	return nil
}

func (m *memSessionStore) DeleteAllSessions() error {
	m.mu.Lock()
	m.sessions = make(map[string]SessionInfo)
	m.mu.Unlock()
	return nil
}

// DeleteSessionsByUsername drops every in-memory session whose Username matches.
// Used by InvalidateUserSessions so per-user revocation (password change, 2FA
// disable) works in tests that wire the SessionStore fallback. Safe to call
// with an unknown username.
func (m *memSessionStore) DeleteSessionsByUsername(username string) error {
	if username == "" {
		return nil
	}
	m.mu.Lock()
	for tok, info := range m.sessions {
		if info.Username == username {
			delete(m.sessions, tok)
		}
	}
	m.mu.Unlock()
	return nil
}
