package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type unavailableRevocationStore struct{ memSessionStore }

func (*unavailableRevocationStore) DeleteSession(string) error {
	return errSimulatedSessionDeleteFailure
}
func (*unavailableRevocationStore) DeleteSessionsByUsername(string) error {
	return errSimulatedSessionDeleteFailure
}
func (*unavailableRevocationStore) DeleteAllSessions() error { return errSimulatedSessionDeleteFailure }
func (*unavailableRevocationStore) DeleteAll() error         { return errSimulatedSessionDeleteFailure }

func TestFailedRevocationCannotRestoreSessions(t *testing.T) {
	for _, action := range []string{"logout", "user", "global"} {
		t.Run(action, func(t *testing.T) {
			st := &unavailableRevocationStore{}
			a := New("old", WithTokenStore(st))
			target, _ := a.IssueSession("alice", "operator", false)
			other, _ := a.IssueSession("bob", "viewer", false)
			switch action {
			case "logout":
				require.Error(t, a.Logout(target))
			case "user":
				require.Error(t, a.InvalidateUserSessions("alice"))
			case "global":
				require.Error(t, a.SetPassword("new"))
			}
			for i := 0; i < 3; i++ {
				require.False(t, a.Validate(target), "revoked token reloaded on request %d", i)
			}
			require.Equal(t, action != "global", a.Validate(other))
			fresh, _ := a.IssueSession("alice", "operator", false)
			require.True(t, a.Validate(fresh), "a fresh login must remain usable")
			_, persisted := st.LookupSession(target)
			require.True(t, persisted, "fixture must retain the failed deletion")
		})
	}
}

type delayedSessionSave struct {
	memSessionStore
	entered, release chan struct{}
}

func (s *delayedSessionSave) SaveSession(token string, info SessionInfo) error {
	close(s.entered)
	<-s.release
	return s.memSessionStore.SaveSession(token, info)
}

func TestRevocationWaitsForSessionIssuance(t *testing.T) {
	for _, bootstrap := range []bool{false, true} {
		t.Run(map[bool]string{false: "managed", true: "bootstrap"}[bootstrap], func(t *testing.T) {
			st := &delayedSessionSave{entered: make(chan struct{}), release: make(chan struct{})}
			a := New("test", WithTokenStore(st))
			issued := make(chan string, 1)
			go func() {
				if bootstrap {
					token, _, _ := a.Login("test", false, "test-client")
					issued <- token
				} else {
					token, _ := a.IssueSession("alice", "operator", false)
					issued <- token
				}
			}()
			<-st.entered
			revoked := make(chan error, 1)
			go func() {
				if bootstrap {
					a.SetPassword("rotated")
					revoked <- nil
				} else {
					revoked <- a.InvalidateUserSessions("alice")
				}
			}()
			select {
			case <-revoked:
				close(st.release)
				<-issued
				t.Fatal("revocation finished before the pending session write")
			case <-time.After(50 * time.Millisecond):
			}
			close(st.release)
			token := <-issued
			require.NoError(t, <-revoked)
			require.False(t, a.Validate(token))
			restarted := New("rotated", WithTokenStore(st))
			require.False(t, restarted.Validate(token))
		})
	}
}
