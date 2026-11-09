package auth

// Regression test for review finding R06: a SessionFor lookup that began before
// a revocation must not re-warm the revoked token into the in-memory cache.
// Adapted from artifacts/review-2026-09-07/repro/internal/auth/*.txt.

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingSessionDeleteStore persists sessions normally but fails every
// DeleteSessionsByUsername call, standing in for an unreachable/slow session
// database.
type failingSessionDeleteStore struct {
	mu   sync.Mutex
	info SessionInfo
	live bool
}

func (s *failingSessionDeleteStore) Save(string, time.Time) error { return nil }
func (s *failingSessionDeleteStore) Lookup(string) (time.Time, bool) {
	return time.Time{}, false
}
func (s *failingSessionDeleteStore) Delete(string) error { return nil }
func (s *failingSessionDeleteStore) DeleteAll() error    { return nil }
func (s *failingSessionDeleteStore) SaveSession(_ string, info SessionInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info, s.live = info, true
	return nil
}
func (s *failingSessionDeleteStore) DeleteSession(string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = false
	return nil
}
func (s *failingSessionDeleteStore) DeleteAllSessions() error { return nil }
func (s *failingSessionDeleteStore) DeleteSessionsByUsername(string) error {
	return errSimulatedSessionDeleteFailure
}
func (s *failingSessionDeleteStore) LookupSession(string) (SessionInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info, s.live
}

var errSimulatedSessionDeleteFailure = errors.New("simulated session store outage")

// InvalidateUserSessionsReportsPersistedDeleteFailure: the persisted delete's
// error must be returned to the caller, not discarded, so an operator can see
// that a revoked user's sessions will come back on the next restart. The
// in-memory revocation still happens — the caller does not get to ignore the
// revocation — but the failure is no longer invisible.
func TestInvalidateUserSessionsReportsPersistedDeleteFailure(t *testing.T) {
	st := &failingSessionDeleteStore{}
	a := New("review-password", WithTokenStore(st))
	tok, _ := a.IssueSession("alice", "operator", false)
	require.NoError(t, st.SaveSession(tok, SessionInfo{Expiry: time.Now().Add(time.Hour), Username: "alice", Role: "operator"}))

	err := a.InvalidateUserSessions("alice")
	require.ErrorIs(t, err, errSimulatedSessionDeleteFailure, "the persisted delete failure must be surfaced")

	assert.False(t, a.Validate(tok), "failed deletes must remain revoked in this process")
	restarted := New("review-test", WithTokenStore(st))
	assert.True(t, restarted.Validate(tok), "the failed deletion is still present on disk")
}

// InvalidateUserSessionsSucceedsWhenNoPersistedStoreIsConfigured: a
// password-only deployment (no SessionStore) has nothing to fail, and an empty
// username is a no-op, so neither reports an error.
func TestInvalidateUserSessionsSucceedsWithoutPersistedStore(t *testing.T) {
	a := New("review-password")
	assert.NoError(t, a.InvalidateUserSessions("alice"))
	assert.NoError(t, a.InvalidateUserSessions(""))
}

type reviewDelayedSessionStore struct {
	mu     sync.Mutex
	info   SessionInfo
	live   bool
	read   chan struct{}
	resume chan struct{}
}

func (s *reviewDelayedSessionStore) Save(string, time.Time) error { return nil }
func (s *reviewDelayedSessionStore) Lookup(string) (time.Time, bool) {
	return time.Time{}, false
}
func (s *reviewDelayedSessionStore) Delete(string) error { return s.DeleteSession("") }
func (s *reviewDelayedSessionStore) DeleteAll() error    { return s.DeleteSession("") }
func (s *reviewDelayedSessionStore) SaveSession(_ string, info SessionInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info = info
	s.live = true
	return nil
}
func (s *reviewDelayedSessionStore) DeleteSession(string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = false
	return nil
}
func (s *reviewDelayedSessionStore) DeleteAllSessions() error { return s.DeleteSession("") }
func (s *reviewDelayedSessionStore) DeleteSessionsByUsername(string) error {
	return s.DeleteSession("")
}
func (s *reviewDelayedSessionStore) LookupSession(string) (SessionInfo, bool) {
	s.mu.Lock()
	info, live := s.info, s.live
	s.mu.Unlock()
	close(s.read)
	<-s.resume
	return info, live
}

func TestReviewRevokedSessionCannotReenterCache(t *testing.T) {
	s := &reviewDelayedSessionStore{info: SessionInfo{Expiry: time.Now().Add(time.Hour), Username: "review", Role: "admin"}, live: true, read: make(chan struct{}), resume: make(chan struct{})}
	a := New("review-password", WithTokenStore(s))
	done := make(chan struct{})
	go func() { _, _ = a.SessionFor("review-token"); close(done) }()
	<-s.read
	a.InvalidateSession("review-token")
	close(s.resume)
	<-done
	a.mu.Lock()
	_, cached := a.tokens["review-token"]
	a.mu.Unlock()
	assert.False(t, cached, "a lookup begun before revocation reinserted the revoked session")
}

// reviewBlockingDeleteStore persists one live session and blocks inside
// DeleteSessionsByUsername until released, so a test can hold a revocation
// mid-flight and observe what a concurrent SessionFor does.
type reviewBlockingDeleteStore struct {
	mu      sync.Mutex
	info    SessionInfo
	live    bool
	entered chan struct{}
	resume  chan struct{}
}

func (s *reviewBlockingDeleteStore) Save(string, time.Time) error { return nil }
func (s *reviewBlockingDeleteStore) Lookup(string) (time.Time, bool) {
	return time.Time{}, false
}
func (s *reviewBlockingDeleteStore) Delete(string) error { return nil }
func (s *reviewBlockingDeleteStore) DeleteAll() error    { return nil }
func (s *reviewBlockingDeleteStore) SaveSession(_ string, info SessionInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info, s.live = info, true
	return nil
}
func (s *reviewBlockingDeleteStore) DeleteSession(string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = false
	return nil
}
func (s *reviewBlockingDeleteStore) DeleteAllSessions() error { return nil }
func (s *reviewBlockingDeleteStore) DeleteSessionsByUsername(string) error {
	close(s.entered)
	<-s.resume
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = false
	return nil
}
func (s *reviewBlockingDeleteStore) LookupSession(string) (SessionInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info, s.live
}

// TestReviewUsernameRevocationIsAtomic covers the username-keyed sibling of the
// race above: InvalidateUserSessions must not let a SessionFor observe its
// half-done state. Before the fix the persisted delete ran after a.mu was
// released, so a lookup landing mid-revocation read the still-present row and
// re-warmed it (its generation snapshot was taken after the bump, so the check
// passed). The fix holds a.mu across the delete, so the lookup must BLOCK until
// the revocation completes — and then find nothing.
func TestReviewUsernameRevocationIsAtomic(t *testing.T) {
	s := &reviewBlockingDeleteStore{
		info:    SessionInfo{Expiry: time.Now().Add(time.Hour), Username: "alice", Role: "operator"},
		entered: make(chan struct{}),
		resume:  make(chan struct{}),
	}
	a := New("review-password", WithTokenStore(s))
	require.NoError(t, s.SaveSession("review-token", s.info))

	invDone := make(chan struct{})
	go func() {
		_ = a.InvalidateUserSessions("alice")
		close(invDone)
	}()
	<-s.entered // revocation is now blocked inside the persisted delete

	type result struct {
		info SessionInfo
		ok   bool
	}
	lookup := make(chan result, 1)
	go func() {
		info, ok := a.SessionFor("review-token")
		lookup <- result{info, ok}
	}()

	// A lookup that can run during the in-flight revocation is exactly the race.
	select {
	case r := <-lookup:
		t.Fatalf("SessionFor returned during the revoked-user's persisted delete: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}

	close(s.resume)
	<-invDone
	r := <-lookup
	assert.False(t, r.ok, "session re-warmed after its username revocation: %+v", r.info)
	a.mu.Lock()
	_, cached := a.tokens["review-token"]
	a.mu.Unlock()
	assert.False(t, cached, "revoked session re-entered the in-memory cache")
}
