package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
)

func userRequest(method, path, id string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, path, body)
	route := chi.NewRouteContext()
	route.URLParams.Add("id", id)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, route))
}

func TestEnrollmentBadCodeKeepsAdminSession(t *testing.T) {
	s, st, _, _ := newServer(t)
	token := loginOK(t, s)
	secret, err := auth.GenerateSecret()
	require.NoError(t, err)
	u := store.User{ID: "enrolling", Username: "enrolling", Role: store.RoleViewer, TotpSecret: secret}
	require.NoError(t, st.SaveUser(context.Background(), u))
	w := do(s, "POST", "/api/users/"+u.ID+"/enable-2fa", token, []byte(`{"code":"invalid"}`))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, http.StatusOK, do(s, "GET", "/api/auth/session", token).Code)
	code, err := auth.Code(secret, time.Now())
	require.NoError(t, err)
	w = do(s, "POST", "/api/users/"+u.ID+"/enable-2fa", token, []byte(`{"code":"`+code+`"}`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestEnrollmentRejectsMalformedBodyWithoutReplacingSecret(t *testing.T) {
	s, st, _, _ := newServer(t)
	u := store.User{ID: "enrolling", Username: "enrolling", Role: store.RoleViewer, TotpSecret: "keep-secret"}
	require.NoError(t, st.SaveUser(context.Background(), u))
	for _, body := range []string{`{"code":`, `{"code":123}`} {
		w := httptest.NewRecorder()
		s.handleEnable2FA(w, userRequest("POST", "/api/users/enrolling/enable-2fa", u.ID, strings.NewReader(body)))
		require.Equal(t, http.StatusBadRequest, w.Code)
		current, err := st.GetUser(context.Background(), u.ID)
		require.NoError(t, err)
		require.Equal(t, u.TotpSecret, current.TotpSecret)
	}
}

type blockedUserWrite struct {
	store.Store
	id      string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockedUserWrite) ChangeUser(ctx context.Context, id string, change func(*store.User) (*store.User, error)) (*store.User, error) {
	if id == s.id {
		s.once.Do(func() { close(s.entered); <-s.release })
	}
	return s.Store.ChangeUser(ctx, id, change)
}

func TestRoleEditAndPasswordResetPreserveBothChanges(t *testing.T) {
	s, st, _, _ := newServer(t)
	u := store.User{ID: "concurrent", Username: "concurrent", Role: store.RoleViewer}
	require.NoError(t, st.SaveUser(context.Background(), u))
	blocked := &blockedUserWrite{Store: st, id: u.ID, entered: make(chan struct{}), release: make(chan struct{})}
	s.store = blocked
	first, second := make(chan struct{}), make(chan struct{})
	w1, w2 := httptest.NewRecorder(), httptest.NewRecorder()
	go func() {
		defer close(first)
		s.handleUserUpdate(w1, userRequest("PUT", "/api/users/concurrent", u.ID, strings.NewReader(`{"role":"operator"}`)))
	}()
	<-blocked.entered
	body, err := json.Marshal(changePasswordBody{NewPassword: "replacement-value"})
	require.NoError(t, err)
	go func() {
		defer close(second)
		s.handleChangePassword(w2, userRequest("POST", "/api/users/concurrent/change", u.ID, strings.NewReader(string(body))))
	}()
	select {
	case <-second:
	case <-time.After(250 * time.Millisecond):
	}
	close(blocked.release)
	<-first
	<-second
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	current, err := st.GetUser(context.Background(), u.ID)
	require.NoError(t, err)
	require.Equal(t, store.RoleOperator, current.Role)
	require.True(t, store.VerifyPassword(current.PasswordHash, "replacement-value"))
}

func TestConcurrentUserCreatesDoNotReplaceEachOther(t *testing.T) {
	s, st, _, _ := newServer(t)
	id := store.UserID("create-once")
	blocked := &blockedUserWrite{Store: st, id: id, entered: make(chan struct{}), release: make(chan struct{})}
	s.store = blocked
	first, second := make(chan struct{}), make(chan struct{})
	w1, w2 := httptest.NewRecorder(), httptest.NewRecorder()
	b1, _ := json.Marshal(userCreateBody{Username: "create-once", Password: "first-value", Role: "admin"})
	b2, _ := json.Marshal(userCreateBody{Username: "create-once", Password: "other-value", Role: "viewer"})
	go func() {
		defer close(first)
		s.handleUserCreate(w1, httptest.NewRequest("POST", "/api/users", strings.NewReader(string(b1))))
	}()
	<-blocked.entered
	go func() {
		defer close(second)
		s.handleUserCreate(w2, httptest.NewRequest("POST", "/api/users", strings.NewReader(string(b2))))
	}()
	select {
	case <-second:
	case <-time.After(200 * time.Millisecond):
	}
	close(blocked.release)
	<-first
	<-second
	require.Equal(t, http.StatusCreated, w1.Code, w1.Body.String())
	require.Equal(t, http.StatusConflict, w2.Code, w2.Body.String())
	u, err := st.GetUser(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, store.RoleAdmin, u.Role)
	require.True(t, store.VerifyPassword(u.PasswordHash, "first-value"))
}

func TestPasswordResetSerializesLoginAndPreservesEnrollment(t *testing.T) {
	s, st, _, _ := newServer(t)
	hash, err := store.HashPassword("original-value")
	require.NoError(t, err)
	u := store.User{ID: "security", Username: "security", Role: store.RoleViewer, PasswordHash: hash}
	require.NoError(t, st.SaveUser(context.Background(), u))
	blocked := &blockedUserWrite{Store: st, id: u.ID, entered: make(chan struct{}), release: make(chan struct{})}
	s.store = blocked
	resetDone, loginDone, enrollDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	reset, login, enroll := httptest.NewRecorder(), httptest.NewRecorder(), httptest.NewRecorder()
	body, _ := json.Marshal(changePasswordBody{NewPassword: "replacement-value"})
	go func() {
		defer close(resetDone)
		s.handleChangePassword(reset, userRequest("POST", "/api/users/security/change", u.ID, strings.NewReader(string(body))))
	}()
	<-blocked.entered
	loginBodyJSON, _ := json.Marshal(loginBody{Username: u.Username, Password: "original-value"})
	go func() {
		defer close(loginDone)
		s.handleLogin(login, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(string(loginBodyJSON))))
	}()
	go func() {
		defer close(enrollDone)
		s.handleEnable2FA(enroll, userRequest("POST", "/api/users/security/enable-2fa", u.ID, strings.NewReader("{}")))
	}()
	select {
	case <-loginDone:
	case <-time.After(200 * time.Millisecond):
	}
	close(blocked.release)
	<-resetDone
	<-loginDone
	<-enrollDone
	require.Equal(t, http.StatusOK, reset.Code, reset.Body.String())
	require.Equal(t, http.StatusUnauthorized, login.Code, login.Body.String())
	require.Equal(t, http.StatusOK, enroll.Code, enroll.Body.String())
	current, err := st.GetUser(context.Background(), u.ID)
	require.NoError(t, err)
	require.NotEmpty(t, current.TotpSecret)
	require.True(t, store.VerifyPassword(current.PasswordHash, "replacement-value"))
}

func TestEnrollmentForAnotherUserDoesNotWaitForFirstUser(t *testing.T) {
	s, st, _, _ := newServer(t)
	for _, id := range []string{"first-user", "other-user"} {
		require.NoError(t, st.SaveUser(context.Background(), store.User{ID: id, Username: id, Role: store.RoleViewer}))
	}
	blocked := &blockedUserWrite{Store: st, id: "first-user", entered: make(chan struct{}), release: make(chan struct{})}
	s.store = blocked
	first, second := make(chan struct{}), make(chan struct{})
	w1, w2 := httptest.NewRecorder(), httptest.NewRecorder()
	go func() {
		defer close(first)
		s.handleEnable2FA(w1, userRequest("POST", "/api/users/first-user/enable-2fa", "first-user", nil))
	}()
	<-blocked.entered
	go func() {
		defer close(second)
		s.handleEnable2FA(w2, userRequest("POST", "/api/users/other-user/enable-2fa", "other-user", nil))
	}()
	completed := false
	select {
	case <-second:
		completed = true
	case <-time.After(time.Second):
	}
	close(blocked.release)
	<-first
	<-second
	require.True(t, completed, "unrelated accounts must remain independent")
	require.Equal(t, http.StatusOK, w1.Code)
	require.Equal(t, http.StatusOK, w2.Code)
}
