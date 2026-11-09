package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

type unavailableUserStore struct{ store.Store }

func issueTestSession(t *testing.T, s *Server, a *auth.Authenticator, username, role string) (string, time.Time) {
	t.Helper()
	require.NoError(t, s.store.SaveUser(context.Background(), store.User{ID: store.UserID(username), Username: username, Role: store.Role(role)}))
	return a.IssueSession(username, role, false)
}

func (s unavailableUserStore) GetUserByUsername(context.Context, string) (store.User, error) {
	return store.User{}, errors.New("user database unavailable")
}

func TestSessionAuthorizationFailsClosedOnUserReadError(t *testing.T) {
	s, st, _, a := newServer(t)
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "admin", Username: "admin", Role: store.RoleAdmin}))
	token, _ := a.IssueSession("admin", "admin", false)
	s.store = unavailableUserStore{st}
	for _, path := range []string{"/api/auth/session", "/api/config/export?include_secrets=true"} {
		w := do(s, http.MethodGet, path, token)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, "%s: %s", path, w.Body.String())
	}
	require.Empty(t, subMetaSubToken(t, s, token))
	s.store = st
	require.Equal(t, http.StatusOK, do(s, http.MethodGet, "/api/auth/session", token).Code)
}

func TestSessionReportsCurrentRoleAndRejectsDeletedUser(t *testing.T) {
	for _, username := range []string{"admin", "other-admin"} {
		t.Run(username, func(t *testing.T) {
			s, st, _, a := newServer(t)
			ctx := context.Background()
			u := store.User{ID: store.UserID(username), Username: username, Role: store.RoleAdmin}
			require.NoError(t, st.SaveUser(ctx, u))
			token, _ := a.IssueSession(username, "admin", false)
			u.Role = store.RoleViewer
			require.NoError(t, st.SaveUser(ctx, u))
			w := do(s, http.MethodGet, "/api/auth/session", token)
			require.Equal(t, http.StatusOK, w.Code)
			var response struct {
				Role string `json:"role"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			require.Equal(t, "viewer", response.Role)
			require.Empty(t, subMetaSubToken(t, s, token))
			require.NoError(t, st.DeleteUser(ctx, u.ID))
			require.Equal(t, http.StatusUnauthorized, do(s, http.MethodGet, "/api/auth/session", token).Code)
			require.Equal(t, http.StatusUnauthorized, do(s, http.MethodGet, "/api/users", token).Code)
			require.Empty(t, subMetaSubToken(t, s, token))
		})
	}
}

func TestSessionExpiryCannotPromoteViewerBetweenReads(t *testing.T) {
	s, st, _, _ := newServer(t)
	base := time.Now()
	var reads atomic.Int32
	var expireBetweenReads atomic.Bool
	s.auth = auth.New("test", auth.WithTTL(time.Hour), auth.WithClock(func() time.Time {
		if expireBetweenReads.Load() && reads.Add(1) > 1 {
			return base.Add(2 * time.Hour)
		}
		return base
	}))
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "viewer", Username: "viewer", Role: store.RoleViewer}))
	token, _ := s.auth.IssueSession("viewer", "viewer", false)
	expireBetweenReads.Store(true)
	w := do(s, http.MethodGet, "/api/users", token)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.EqualValues(t, 1, reads.Load())
}

func TestDevSessionReturnsIdentityWithoutAuthenticator(t *testing.T) {
	s, _, _, _ := newServer(t)
	s.auth = nil
	w := do(s, http.MethodGet, "/api/auth/session", "dev")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"authenticated":true`)
	require.Contains(t, w.Body.String(), `"role":"admin"`)
}

func TestBootstrapSessionAndAccountlessLegacyCompatibility(t *testing.T) {
	s, _, _, a := newServer(t)
	bootstrap := loginOK(t, s)
	for _, token := range []string{bootstrap, func() string { token, _ := a.IssueSession("", "", false); return token }()} {
		w := do(s, http.MethodGet, "/api/auth/session", token)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"username":"admin"`)
		require.Contains(t, w.Body.String(), `"role":"admin"`)
		require.Equal(t, testSubToken, subMetaSubToken(t, s, token))
	}
}

func TestSessionRejectsDisabledAndInvalidRole(t *testing.T) {
	for _, u := range []store.User{
		{ID: "disabled", Username: "disabled", Role: store.RoleAdmin, Disabled: true},
		{ID: "invalid", Username: "invalid", Role: "unknown"},
	} {
		t.Run(u.Username, func(t *testing.T) {
			s, st, _, a := newServer(t)
			require.NoError(t, st.SaveUser(context.Background(), u))
			token, _ := a.IssueSession(u.Username, "admin", false)
			require.Equal(t, http.StatusForbidden, do(s, http.MethodGet, "/api/auth/session", token).Code)
			require.Empty(t, subMetaSubToken(t, s, token))
		})
	}
}
