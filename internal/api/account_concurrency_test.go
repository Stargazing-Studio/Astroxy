package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

type userReadBarrier struct {
	store.Store
	wait  *sync.WaitGroup
	users bool
}

func (s userReadBarrier) ListUsers(ctx context.Context) ([]store.User, error) {
	u, err := s.Store.ListUsers(ctx)
	if s.users {
		s.wait.Done()
		s.wait.Wait()
	}
	return u, err
}
func (s userReadBarrier) GetUserByUsername(ctx context.Context, username string) (store.User, error) {
	u, err := s.Store.GetUserByUsername(ctx, username)
	if !s.users {
		s.wait.Done()
		s.wait.Wait()
	}
	return u, err
}

func TestTwoInstancesCannotDemoteBothAdministrators(t *testing.T) {
	a, b, sa, sb := sharedSessionServers(t)
	for _, name := range []string{"first", "second"} {
		require.NoError(t, sa.SaveUser(context.Background(), store.User{ID: name, Username: name, Role: store.RoleAdmin}))
	}
	var barrier sync.WaitGroup
	barrier.Add(2)
	a.store = userReadBarrier{sa, &barrier, true}
	b.store = userReadBarrier{sb, &barrier, true}
	results := make(chan int, 2)
	for i, srv := range []*Server{a, b} {
		go func() {
			id := []string{"first", "second"}[i]
			w := httptest.NewRecorder()
			srv.handleUserUpdate(w, userRequest(http.MethodPut, "/api/users/"+id, id, strings.NewReader(`{"role":"viewer"}`)))
			results <- w.Code
		}()
	}
	var codes []int
	for range 2 {
		select {
		case code := <-results:
			codes = append(codes, code)
		case <-time.After(5 * time.Second):
			t.Fatal("account changes blocked")
		}
	}
	require.ElementsMatch(t, []int{200, 409}, codes)
	users, err := sa.ListUsers(context.Background())
	require.NoError(t, err)
	count := 0
	for _, u := range users {
		if u.Role == store.RoleAdmin && !u.Disabled {
			count++
		}
	}
	require.Equal(t, 1, count)
}

func TestTwoInstancesConsumeBackupCodeOnce(t *testing.T) {
	a, b, sa, sb := sharedSessionServers(t)
	hash, err := store.HashBackupCode("one-time-code")
	require.NoError(t, err)
	u := store.User{ID: "alice", Username: "alice", Role: store.RoleOperator, TotpEnabled: true, BackupCodes: []string{hash}}
	require.NoError(t, sa.SaveUser(context.Background(), u))
	var barrier sync.WaitGroup
	barrier.Add(2)
	a.store = userReadBarrier{sa, &barrier, false}
	b.store = userReadBarrier{sb, &barrier, false}
	results := make(chan int, 2)
	for _, srv := range []*Server{a, b} {
		challenge := srv.auth.IssueChallenge(u.Username, string(u.Role), false)
		go func() {
			body, _ := json.Marshal(login2FABody{ChallengeToken: challenge, Code: "one-time-code"})
			w := httptest.NewRecorder()
			srv.handleLogin2FA(w, httptest.NewRequest(http.MethodPost, "/api/auth/login/2fa", strings.NewReader(string(body))))
			results <- w.Code
		}()
	}
	var codes []int
	for range 2 {
		select {
		case code := <-results:
			codes = append(codes, code)
		case <-time.After(5 * time.Second):
			t.Fatal("backup-code login blocked")
		}
	}
	require.ElementsMatch(t, []int{200, 401}, codes)
}

type blockedSharedSessionSave struct {
	auth.TokenStore
	auth.SharedSessionStore
	entered, release chan struct{}
}

func (s *blockedSharedSessionSave) WriteSession(ctx context.Context, token string, info auth.SessionInfo) error {
	close(s.entered)
	<-s.release
	return s.SharedSessionStore.WriteSession(ctx, token, info)
}

func TestPasswordResetRejectsLoginAlreadyVerifiedOnOtherInstance(t *testing.T) {
	a, b, sa, sb := sharedSessionServers(t)
	hash, err := store.HashPassword("old-test-password")
	require.NoError(t, err)
	u := store.User{ID: "alice", Username: "alice", Role: store.RoleOperator, PasswordHash: hash}
	require.NoError(t, sa.SaveUser(context.Background(), u))
	ts := sb.(interface{ TokenStore() auth.TokenStore }).TokenStore()
	block := &blockedSharedSessionSave{TokenStore: ts, SharedSessionStore: ts.(auth.SharedSessionStore), entered: make(chan struct{}), release: make(chan struct{})}
	b.auth = auth.New("test", auth.WithTokenStore(block))
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- do(b, http.MethodPost, "/api/auth/login", "", []byte(`{"username":"alice","password":"old-test-password"}`))
	}()
	select {
	case <-block.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("login did not reach persistence")
	}
	w := httptest.NewRecorder()
	a.handleChangePassword(w, userRequest(http.MethodPost, "/api/users/alice/change-password", "alice", strings.NewReader(`{"new_password":"new-test-password"}`)))
	close(block.release)
	require.Equal(t, 200, w.Code, w.Body.String())
	login := <-done
	if login.Code == 200 {
		var result struct {
			Token string `json:"token"`
		}
		require.NoError(t, json.Unmarshal(login.Body.Bytes(), &result))
		require.Equal(t, 401, do(a, http.MethodGet, "/api/auth/session", result.Token).Code, "old credentials minted a usable session after reset")
	} else {
		require.Equal(t, 401, login.Code, login.Body.String())
	}
}

func TestPasswordResetInvalidatesOtherInstancePending2FA(t *testing.T) {
	a, b, sa, _ := sharedSessionServers(t)
	hash, err := store.HashPassword("before-reset")
	require.NoError(t, err)
	secret, err := auth.GenerateSecret()
	require.NoError(t, err)
	u := store.User{ID: "alice", Username: "alice", Role: store.RoleOperator, PasswordHash: hash, TotpEnabled: true, TotpSecret: secret}
	require.NoError(t, sa.SaveUser(context.Background(), u))
	login := do(b, http.MethodPost, "/api/auth/login", "", []byte(`{"username":"alice","password":"before-reset"}`))
	require.Equal(t, 200, login.Code, login.Body.String())
	var step struct {
		Challenge string `json:"challenge_token"`
	}
	require.NoError(t, json.Unmarshal(login.Body.Bytes(), &step))
	w := httptest.NewRecorder()
	a.handleChangePassword(w, userRequest(http.MethodPost, "/api/users/alice/change-password", "alice", strings.NewReader(`{"new_password":"after-reset"}`)))
	require.Equal(t, 200, w.Code, w.Body.String())
	code, err := auth.Code(secret, time.Now())
	require.NoError(t, err)
	body, _ := json.Marshal(login2FABody{ChallengeToken: step.Challenge, Code: code})
	require.Equal(t, 401, do(b, http.MethodPost, "/api/auth/login/2fa", "", body).Code)
}

func TestRecreatedUsernameDoesNotInheritDeletedSessions(t *testing.T) {
	a, b, sa, _ := sharedSessionServers(t)
	_, err := sa.ChangeUser(context.Background(), "alice", func(*store.User) (*store.User, error) {
		return &store.User{ID: "alice", Username: "alice", Role: store.RoleOperator}, nil
	})
	require.NoError(t, err)
	u, err := sa.GetUser(context.Background(), "alice")
	require.NoError(t, err)
	old, _, err := b.auth.CreateUserSession(context.Background(), u.Username, string(u.Role), u.SessionVersion, false)
	require.NoError(t, err)
	_, err = sa.ChangeUser(context.Background(), "alice", func(*store.User) (*store.User, error) { return nil, nil })
	require.NoError(t, err)
	_, err = sa.ChangeUser(context.Background(), "alice", func(*store.User) (*store.User, error) {
		return &store.User{ID: "alice", Username: "alice", Role: store.RoleAdmin}, nil
	})
	require.NoError(t, err)
	require.Equal(t, 401, do(a, http.MethodGet, "/api/auth/session", old).Code)
}

type delayedVersionDelete struct {
	auth.TokenStore
	auth.SharedSessionStore
	auth.SessionVersionStore
	entered, release chan struct{}
}

func (s *delayedVersionDelete) DeleteSessionsByVersion(username, version string) error {
	close(s.entered)
	<-s.release
	return s.SessionVersionStore.DeleteSessionsByVersion(username, version)
}

func TestLateRevocationPreservesLoginWithNewPassword(t *testing.T) {
	a, b, sa, _ := sharedSessionServers(t)
	u, err := sa.ChangeUser(context.Background(), "alice", func(*store.User) (*store.User, error) {
		return &store.User{ID: "alice", Username: "alice", Role: store.RoleOperator}, nil
	})
	require.NoError(t, err)
	old, _, err := b.auth.CreateUserSession(context.Background(), u.Username, string(u.Role), u.SessionVersion, false)
	require.NoError(t, err)
	ts := sa.(interface{ TokenStore() auth.TokenStore }).TokenStore()
	block := &delayedVersionDelete{TokenStore: ts, SharedSessionStore: ts.(auth.SharedSessionStore), SessionVersionStore: ts.(auth.SessionVersionStore), entered: make(chan struct{}), release: make(chan struct{})}
	a.auth = auth.New("test", auth.WithTokenStore(block))
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		a.handleChangePassword(w, userRequest(http.MethodPost, "/api/users/alice/change-password", "alice", strings.NewReader(`{"new_password":"fresh-credential"}`)))
		done <- w.Code
	}()
	select {
	case <-block.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("reset did not reach revocation")
	}
	login := do(b, http.MethodPost, "/api/auth/login", "", []byte(`{"username":"alice","password":"fresh-credential"}`))
	close(block.release)
	require.Equal(t, 200, <-done)
	require.Equal(t, 200, login.Code, login.Body.String())
	var result struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(login.Body.Bytes(), &result))
	require.Equal(t, 200, do(a, http.MethodGet, "/api/auth/session", result.Token).Code)
	require.Equal(t, 401, do(b, http.MethodGet, "/api/auth/session", old).Code)
}

type failedVersionDelete struct {
	auth.TokenStore
	auth.SharedSessionStore
}

func (*failedVersionDelete) DeleteSessionsByVersion(string, string) error {
	return errors.New("delete unavailable")
}

func TestAccountVersionRejectsResidualSessionAfterRestart(t *testing.T) {
	a, b, sa, _ := sharedSessionServers(t)
	u, err := sa.ChangeUser(context.Background(), "alice", func(*store.User) (*store.User, error) {
		return &store.User{ID: "alice", Username: "alice", Role: store.RoleOperator}, nil
	})
	require.NoError(t, err)
	old, _, err := b.auth.CreateUserSession(context.Background(), u.Username, string(u.Role), u.SessionVersion, false)
	require.NoError(t, err)
	ts := sa.(interface{ TokenStore() auth.TokenStore }).TokenStore()
	a.auth = auth.New("test", auth.WithTokenStore(&failedVersionDelete{TokenStore: ts, SharedSessionStore: ts.(auth.SharedSessionStore)}))
	w := httptest.NewRecorder()
	a.handleChangePassword(w, userRequest(http.MethodPost, "/api/users/alice/change-password", "alice", strings.NewReader(`{"new_password":"fresh-credential"}`)))
	require.Equal(t, 200, w.Code, w.Body.String())
	_, stored := ts.(auth.SessionStore).LookupSession(old)
	require.True(t, stored, "failed cleanup must leave the old row in this fixture")
	a.auth = auth.New("test", auth.WithTokenStore(ts))
	require.Equal(t, 401, do(a, http.MethodGet, "/api/auth/session", old).Code)
	require.Equal(t, 401, do(b, http.MethodGet, "/api/auth/session", old).Code)
	login := do(a, http.MethodPost, "/api/auth/login", "", []byte(`{"username":"alice","password":"fresh-credential"}`))
	require.Equal(t, 200, login.Code, login.Body.String())
}
