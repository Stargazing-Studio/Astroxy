package api

// Regression tests for review findings R01–R07 (auth/account security).
// Adapted from artifacts/review-2026-09-07/repro/internal/api/*.txt; the
// R24/R25/R26/R38 cases from that archive live in other files and are not
// duplicated here.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// UsernameLessLoginGateRefusesWhenAdminRenamed: the bootstrap gate must ask
// "does ANY enabled managed admin exist?", not "is there an account called
// admin?". Here the only admin is named something else, so the old
// GetUserByUsername("admin") probe missed and the request fell through to the
// bootstrap password — re-opening the bypass for an operator who deleted the
// seeded admin. The username-less form must instead be refused.
func TestUsernameLessLoginGateRefusesWhenAdminRenamed(t *testing.T) {
	s, st, _, _ := newServer(t)
	hash, err := store.HashPassword("managed-password")
	require.NoError(t, err)
	require.NoError(t, st.SaveUser(context.Background(), store.User{
		ID: store.UserID("root"), Username: "root", PasswordHash: hash, Role: store.RoleAdmin,
	}))

	w := do(s, "POST", "/api/auth/login", "", []byte(`{"password":"admin"}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "bootstrap password must not work once any managed admin exists")
	assert.NotContains(t, w.Body.String(), "token")

	// The managed password is likewise not usable without naming the account:
	// the server has no way to know which admin the caller means.
	w = do(s, "POST", "/api/auth/login", "", []byte(`{"password":"managed-password"}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "username-less login must not be resolved to an arbitrary admin")
	assert.NotContains(t, w.Body.String(), "token")

	// Naming the account still works.
	w = do(s, "POST", "/api/auth/login", "", []byte(`{"username":"root","password":"managed-password"}`))
	require.Equal(t, http.StatusOK, w.Code, "named managed login must keep working")
	assert.Contains(t, w.Body.String(), "token")
}

// BootstrapLoginStaysOpenWithoutManagedAdmin: a password-only deployment that
// has created no managed admin keeps the legacy username-less form.
func TestBootstrapLoginStaysOpenWithoutManagedAdmin(t *testing.T) {
	s, st, _, _ := newServer(t)
	hash, err := store.HashPassword("operator-password")
	require.NoError(t, err)
	require.NoError(t, st.SaveUser(context.Background(), store.User{
		ID: store.UserID("op"), Username: "op", PasswordHash: hash, Role: store.RoleOperator,
	}))

	w := do(s, "POST", "/api/auth/login", "", []byte(`{"password":"admin"}`))
	require.Equal(t, http.StatusOK, w.Code, "no managed admin exists: bootstrap path must stay open")
	assert.Contains(t, w.Body.String(), "token")
}

// DisabledAdminDoesNotCloseTheBootstrapGate: the gate counts only ENABLED
// admins, matching the last-enabled-admin guard the user handlers enforce. A
// suspended admin is not a usable account, so a deployment whose only admin is
// disabled is still a password-only deployment.
func TestDisabledAdminDoesNotCloseBootstrapGate(t *testing.T) {
	s, st, _, _ := newServer(t)
	hash, err := store.HashPassword("operator-password")
	require.NoError(t, err)
	require.NoError(t, st.SaveUser(context.Background(), store.User{
		ID: store.UserID("root"), Username: "root", PasswordHash: hash, Role: store.RoleAdmin, Disabled: true,
	}))

	w := do(s, "POST", "/api/auth/login", "", []byte(`{"password":"admin"}`))
	require.Equal(t, http.StatusOK, w.Code, "a disabled admin must not hold the bootstrap gate open")
	assert.Contains(t, w.Body.String(), "token")
}

// R02: a viewer reading GET /api/config must not receive entry key material;
// the admin-only /api/entry/keys endpoint is the sole source of secrets.
func TestReviewConfigReadLeaksKeys(t *testing.T) {
	s, _, _, viewer := rbacTestServer(t)
	s.cfg.Entry.APIKeys = []config.APIKeyConfig{{Name: "test-client", Key: "review-fixture-secret"}}
	w := do(s, "GET", "/api/config", viewer)
	require.Equal(t, 200, w.Code)
	assert.NotContains(t, w.Body.String(), "review-fixture-secret", "viewer must not read entry keys")
}

// R03: the redacted export must not mutate the live config (the Entry.APIKeys
// slice aliases the running config's backing array unless deep-copied).
func TestReviewExportMustNotMutateConfig(t *testing.T) {
	s, admin, _, _ := rbacTestServer(t)
	s.cfg.Entry.APIKeys = []config.APIKeyConfig{{Name: "test-client", Key: "review-fixture-secret"}}
	w := do(s, "GET", "/api/config/export", admin)
	require.Equal(t, 200, w.Code)
	assert.Equal(t, "review-fixture-secret", s.cfg.Entry.APIKeys[0].Key, "GET export changed live config")
}

// R07: creating a user whose username already exists must conflict, not
// overwrite the existing account (role/password/2FA).
func TestReviewDuplicateCreateMustNotReplaceLastAdmin(t *testing.T) {
	s, st, _, a := newServer(t)
	hash, err := store.HashPassword("review-password")
	require.NoError(t, err)
	u := store.User{ID: store.UserID("admin"), Username: "admin", Role: store.RoleAdmin, PasswordHash: hash, TotpEnabled: true, TotpSecret: "JBSWY3DPEHPK3PXP"}
	require.NoError(t, st.SaveUser(context.Background(), u))
	tok, _ := a.IssueSession("admin", "admin", false)
	w := do(s, "POST", "/api/users", tok, []byte(`{"username":"admin","password":"changed","role":"viewer"}`))
	assert.Equal(t, 409, w.Code, "duplicate create must conflict")
	got, err := st.GetUser(context.Background(), u.ID)
	require.NoError(t, err)
	assert.Equal(t, store.RoleAdmin, got.Role)
	assert.True(t, got.TotpEnabled)
}

// R04: a demoted user's existing token must lose its old authority
// immediately (effective role comes from the store, not the token).
func TestReviewRoleDemotionRevokesOldAuthority(t *testing.T) {
	s, admin, operator, _ := rbacTestServer(t)
	w := do(s, "PUT", "/api/users/u-op", admin, []byte(`{"role":"viewer"}`))
	require.Equal(t, 200, w.Code)
	w = do(s, "POST", "/api/nodes", operator, []byte(`{"host":"192.0.2.1","port":8080,"protocol":"http"}`))
	assert.Equal(t, 403, w.Code, "demoted viewer still has operator token")
}

// R01: omitting the username must not bypass an enrolled managed admin's 2FA.
// Once ANY enabled managed admin exists the username-less form is refused
// outright (the server cannot know which admin the caller means, so it cannot
// safely pick one), which is strictly stronger than resolving to one account.
func TestReviewBootstrapBypassesManaged2FA(t *testing.T) {
	s, st, _, _ := newServer(t)
	hash, err := store.HashPassword("admin")
	require.NoError(t, err)
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: store.UserID("admin"), Username: "admin", PasswordHash: hash, Role: store.RoleAdmin, TotpEnabled: true, TotpSecret: "JBSWY3DPEHPK3PXP"}))
	w := do(s, "POST", "/api/auth/login", "", []byte(`{"username":"admin","password":"admin"}`))
	require.Contains(t, w.Body.String(), "challenge_token")
	w = do(s, "POST", "/api/auth/login", "", []byte(`{"password":"admin"}`))
	assert.NotContains(t, w.Body.String(), "token", "omitting username must not mint a bootstrap session")
	assert.Equal(t, http.StatusUnauthorized, w.Code, "username-less login must be refused once a managed admin exists")
	assert.False(t, s.auth.Validate(""), "no session was issued")
}

// R05: a disabled account must not be able to complete a challenge that was
// issued before the disable.
func TestReviewDisabledUserCannotFinishChallenge(t *testing.T) {
	s, st, _, a := newServer(t)
	secret := "JBSWY3DPEHPK3PXP"
	u := store.User{ID: "review-user", Username: "review-user", Role: store.RoleAdmin, TotpEnabled: true, TotpSecret: secret}
	require.NoError(t, st.SaveUser(context.Background(), u))
	challenge := a.IssueChallenge(u.Username, "admin", false)
	u.Disabled = true
	require.NoError(t, st.SaveUser(context.Background(), u))
	_ = a.InvalidateUserSessions(u.Username)
	code, err := auth.Code(secret, time.Now())
	require.NoError(t, err)
	body, _ := json.Marshal(map[string]string{"challenge_token": challenge, "code": code})
	w := do(s, "POST", "/api/auth/login/2fa", "", body)
	assert.NotEqual(t, 200, w.Code, "disabled account got a fresh admin session")
}

// R06: logout must resolve the token from the cookie too, not just the Bearer
// header, so a browser logout actually revokes the server-side session.
func TestReviewCookieLogoutRevokesToken(t *testing.T) {
	s, _, _, a := newServer(t)
	tok, _, err := a.Login("admin", false, "review")
	require.NoError(t, err)
	r := httptest.NewRequest("POST", "/api/auth/logout", nil)
	r.AddCookie(&http.Cookie{Name: "session", Value: tok})
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	require.Equal(t, 200, w.Code)
	assert.False(t, a.Validate(tok), "cookie logout left token valid")
}
