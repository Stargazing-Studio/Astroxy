package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func sharedSessionServers(t *testing.T) (*Server, *Server, store.Store, store.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shared.db")
	open := func() (*Server, store.Store) {
		st, err := store.OpenSQLStore("sqlite", path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		a := auth.New("test-bootstrap", auth.WithTokenStore(st.(interface{ TokenStore() auth.TokenStore }).TokenStore()))
		cfg := &config.Config{}
		cfg.ApplyDefaults()
		return New(st, nil, cfg, filepath.Join(t.TempDir(), "config.yaml"), WithAuth(a)), st
	}
	a, stA := open()
	b, stB := open()
	return a, b, stA, stB
}

type sharedSessionFaults struct {
	auth.TokenStore
	auth.SharedSessionStore
	readErr, writeErr error
}

func (s *sharedSessionFaults) ReadSession(ctx context.Context, token string) (auth.SessionInfo, error) {
	if s.readErr != nil {
		return auth.SessionInfo{}, s.readErr
	}
	return s.SharedSessionStore.ReadSession(ctx, token)
}

func (s *sharedSessionFaults) WriteSession(ctx context.Context, token string, info auth.SessionInfo) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	return s.SharedSessionStore.WriteSession(ctx, token, info)
}

func TestSharedSessionOutageRecoversWithoutLosingSession(t *testing.T) {
	a, b, st, stB := sharedSessionServers(t)
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "alice", Username: "alice", Role: store.RoleAdmin}))
	ts := stB.(interface{ TokenStore() auth.TokenStore }).TokenStore()
	faults := &sharedSessionFaults{TokenStore: ts, SharedSessionStore: ts.(auth.SharedSessionStore)}
	b.auth = auth.New("test", auth.WithTokenStore(faults))
	token, _ := a.auth.IssueSession("alice", "admin", false)
	require.Equal(t, 200, do(b, http.MethodGet, "/api/auth/session", token).Code)
	faults.readErr = errors.New("temporary database outage")
	w := do(b, http.MethodGet, "/api/auth/session", token)
	require.Equal(t, 503, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "temporary database outage")
	b.SetSubToken("shared-session-test-sub")
	meta := do(b, http.MethodGet, "/api/sub/meta", token)
	require.Equal(t, 200, meta.Code)
	require.NotContains(t, meta.Body.String(), "shared-session-test-sub")
	faults.readErr = nil
	require.Equal(t, 200, do(b, http.MethodGet, "/api/auth/session", token).Code)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := b.auth.SessionForContext(cancelled, token)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSessionWriteFailureReturns503WithoutCookie(t *testing.T) {
	for _, managed := range []bool{false, true} {
		t.Run(map[bool]string{false: "bootstrap", true: "managed"}[managed], func(t *testing.T) {
			a, _, st, _ := sharedSessionServers(t)
			ts := st.(interface{ TokenStore() auth.TokenStore }).TokenStore()
			faults := &sharedSessionFaults{TokenStore: ts, SharedSessionStore: ts.(auth.SharedSessionStore), writeErr: errors.New("disk write failed")}
			a.auth = auth.New("test-bootstrap", auth.WithTokenStore(faults))
			body := map[string]any{"password": "test-bootstrap"}
			if managed {
				hash, err := store.HashPassword("test-bootstrap")
				require.NoError(t, err)
				require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "alice", Username: "alice", Role: store.RoleAdmin, PasswordHash: hash}))
				body["username"] = "alice"
			}
			encoded, err := json.Marshal(body)
			require.NoError(t, err)
			w := do(a, http.MethodPost, "/api/auth/login", "", encoded)
			require.Equal(t, 503, w.Code, w.Body.String())
			require.Empty(t, w.Result().Cookies())
			require.NotContains(t, w.Body.String(), `"token"`)
			faults.writeErr = nil
			w = do(a, http.MethodPost, "/api/auth/login", "", encoded)
			require.Equal(t, 200, w.Code, w.Body.String())
			var result struct {
				Token string `json:"token"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			require.NotEmpty(t, result.Token)
			require.True(t, a.auth.Validate(result.Token))
		})
	}
}

func TestSharedSessionReadChecksExpiryAfterDatabaseWait(t *testing.T) {
	a, _, st, _ := sharedSessionServers(t)
	ts := st.(interface{ TokenStore() auth.TokenStore }).TokenStore()
	base := time.Now()
	clock := base
	a.auth = auth.New("test", auth.WithTokenStore(ts), auth.WithClock(func() time.Time { current := clock; clock = clock.Add(2 * time.Hour); return current }))
	require.NoError(t, ts.(auth.SessionStore).SaveSession("short-session", auth.SessionInfo{Expiry: base.Add(time.Hour)}))
	_, err := a.auth.SessionForContext(context.Background(), "short-session")
	require.ErrorIs(t, err, auth.ErrSessionInvalid)
}

func TestSharedSQLRevocationRejectsWarmSessions(t *testing.T) {
	for _, action := range []string{"logout", "user", "global", "replace-persisted-identity"} {
		t.Run(action, func(t *testing.T) {
			a, b, st, _ := sharedSessionServers(t)
			user := store.User{ID: "alice", Username: "alice", Role: store.RoleOperator}
			require.NoError(t, st.SaveUser(context.Background(), user))
			token, _ := a.auth.IssueSession("alice", "operator", false)
			for _, srv := range []*Server{a, b} {
				require.Equal(t, http.StatusOK, do(srv, http.MethodGet, "/api/auth/session", token).Code)
			}
			switch action {
			case "logout":
				require.Equal(t, http.StatusOK, do(a, http.MethodPost, "/api/auth/logout", token).Code)
			case "user":
				require.NoError(t, a.auth.InvalidateUserSessions("alice"))
			case "global":
				require.NoError(t, a.auth.SetPassword("replacement-bootstrap"))
			case "replace-persisted-identity":
				require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "bob", Username: "bob", Role: store.RoleViewer}))
				info, _ := a.auth.SessionFor(token)
				info.Username, info.Role = "bob", "viewer"
				require.NoError(t, st.(interface{ TokenStore() auth.TokenStore }).TokenStore().(auth.SessionStore).SaveSession(token, info))
			}
			w := do(b, http.MethodGet, "/api/auth/session", token)
			if action == "replace-persisted-identity" {
				require.Equal(t, http.StatusOK, w.Code)
				var info map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
				require.Equal(t, "bob", info["username"])
				require.Equal(t, "viewer", info["role"])
			} else {
				require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
			}
		})
	}
}

func TestSharedSessionDatabaseFailureDoesNotTrustWarmToken(t *testing.T) {
	a, b, st, stB := sharedSessionServers(t)
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "alice", Username: "alice", Role: store.RoleOperator}))
	token, _ := a.auth.IssueSession("alice", "operator", false)
	require.True(t, b.auth.Validate(token))
	require.NoError(t, stB.Close())
	require.False(t, b.auth.Validate(token), "a shared-store failure cannot fall back to cached authorization")
	w := do(b, http.MethodGet, "/api/auth/session", token)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

func TestUserChangesReachOtherSQLInstance(t *testing.T) {
	for _, action := range []string{"password", "disable", "role", "delete"} {
		t.Run(action, func(t *testing.T) {
			a, b, st, _ := sharedSessionServers(t)
			for _, u := range []store.User{
				{ID: "admin", Username: "admin", Role: store.RoleAdmin},
				{ID: "alice", Username: "alice", Role: store.RoleOperator},
				{ID: "bob", Username: "bob", Role: store.RoleViewer},
			} {
				require.NoError(t, st.SaveUser(context.Background(), u))
			}
			admin, _ := a.auth.IssueSession("admin", "admin", false)
			target, _ := b.auth.IssueSession("alice", "operator", false)
			other, _ := b.auth.IssueSession("bob", "viewer", false)
			require.Equal(t, 200, do(b, http.MethodGet, "/api/auth/session", target).Code)
			switch action {
			case "password":
				body, err := json.Marshal(changePasswordBody{NewPassword: "new-test-password"})
				require.NoError(t, err)
				w := do(a, http.MethodPost, "/api/users/alice/change-password", admin, body)
				require.Equal(t, 200, w.Code, w.Body.String())
			case "disable":
				require.Equal(t, 200, do(a, http.MethodPut, "/api/users/alice", admin, []byte(`{"disabled":true}`)).Code)
			case "role":
				require.Equal(t, 200, do(a, http.MethodPut, "/api/users/alice", admin, []byte(`{"role":"viewer"}`)).Code)
			case "delete":
				require.Equal(t, 204, do(a, http.MethodDelete, "/api/users/alice", admin).Code)
			}
			w := do(b, http.MethodGet, "/api/auth/session", target)
			if action == "role" {
				require.Equal(t, 200, w.Code, w.Body.String())
				require.Contains(t, w.Body.String(), `"role":"viewer"`)
				require.Equal(t, 403, do(b, http.MethodPost, "/api/check", target).Code)
			} else {
				require.Equal(t, 401, w.Code, w.Body.String())
			}
			require.Equal(t, 200, do(b, http.MethodGet, "/api/auth/session", other).Code)
		})
	}
}
