package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// rbacTestServer builds a Server wired with the real authenticator + three RBAC
// users (admin/operator/viewer) so the full rbacAllowed matrix can be exercised
// against the router with each role's bearer token. It is the regression guard
// for C1: before the GET-branch of rbacAllowed was tightened, a viewer (or
// operator) could exfiltrate cleartext secrets via
// GET /api/config/export?include_secrets=true and key material via
// GET /api/entry/keys. This file would have caught that.
func rbacTestServer(t *testing.T) (s *Server, adminTok, operatorTok, viewerTok string) {
	t.Helper()
	s, st, _, a := newServer(t)

	// Seed the three RBAC principals directly in the user store so we can mint
	// their sessions via IssueSession (bypassing the login + 2FA dance, which is
	// not what this test exercises).
	ctx := context.Background()
	for _, u := range []store.User{
		{ID: "u-admin", Username: "admin-rbac", Role: store.RoleAdmin, CreatedAt: time.Now()},
		{ID: "u-op", Username: "operator-rbac", Role: store.RoleOperator, CreatedAt: time.Now()},
		{ID: "u-viewer", Username: "viewer-rbac", Role: store.RoleViewer, CreatedAt: time.Now()},
	} {
		// memStore requires a non-empty PasswordHash on login only; the seed
		// here bypasses login entirely (we mint sessions below), so an empty
		// hash is fine.
		require.NoError(t, st.SaveUser(ctx, u))
	}
	adminTok, _ = a.IssueSession("admin-rbac", string(store.RoleAdmin), false)
	operatorTok, _ = a.IssueSession("operator-rbac", string(store.RoleOperator), false)
	viewerTok, _ = a.IssueSession("viewer-rbac", string(store.RoleViewer), false)
	require.NotEmpty(t, adminTok)
	require.NotEmpty(t, operatorTok)
	require.NotEmpty(t, viewerTok)
	return s, adminTok, operatorTok, viewerTok
}

// TestRBACViewerRejectionMatrix asserts that a viewer token is rejected (403)
// from every admin/operator-only surface and accepted (200) from the read-only
// surfaces it is allowed. It is the direct regression guard for C1.
func TestRBACViewerRejectionMatrix(t *testing.T) {
	s, _, _, viewerTok := rbacTestServer(t)

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   []byte
		want   int
	}{
		// C1: secret-exfiltrating GETs must be admin-only even on the GET branch.
		{"viewer GET config export secrets", "GET", "/api/config/export?include_secrets=true", nil, http.StatusForbidden},
		{"viewer GET entry keys", "GET", "/api/entry/keys", nil, http.StatusForbidden},
		{"viewer GET users", "GET", "/api/users", nil, http.StatusForbidden},
		// Admin/operator mutation surfaces: viewer is rejected.
		{"viewer POST backup", "POST", "/api/backup", nil, http.StatusForbidden},
		{"viewer POST restore", "POST", "/api/restore", []byte("x"), http.StatusForbidden},
		{"viewer POST config import", "POST", "/api/config/import", []byte("auth:\n  password: x\n"), http.StatusForbidden},
		{"viewer POST nodes", "POST", "/api/nodes", []byte(`{"host":"1.2.3.4","port":8080,"protocol":"http"}`), http.StatusForbidden},
		// Allowed reads for a viewer.
		{"viewer GET stats", "GET", "/api/stats", nil, http.StatusOK},
		{"viewer GET nodes", "GET", "/api/nodes", nil, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := do(s, tc.method, tc.target, viewerTok, tc.body)
			assert.Equal(t, tc.want, w.Code, "body: %s", w.Body.String())
		})
	}
}

// TestRBACOperatorRejectionMatrix asserts that an operator token is rejected
// (403) from every admin-only surface but can perform the operational
// mutations a viewer cannot. Operators must not enumerate users or exfiltrate
// secrets/config — the same C1 GET-branch guard applies.
func TestRBACOperatorRejectionMatrix(t *testing.T) {
	s, _, operatorTok, _ := rbacTestServer(t)

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   []byte
		want   int
	}{
		// Admin-only surfaces: operator is rejected (C1 GET-branch + mutation switch).
		{"operator GET users", "GET", "/api/users", nil, http.StatusForbidden},
		{"operator GET config export secrets", "GET", "/api/config/export?include_secrets=true", nil, http.StatusForbidden},
		{"operator GET entry keys", "GET", "/api/entry/keys", nil, http.StatusForbidden},
		{"operator POST backup", "POST", "/api/backup", nil, http.StatusForbidden},
		{"operator POST restore", "POST", "/api/restore", []byte("x"), http.StatusForbidden},
		{"operator POST config import", "POST", "/api/config/import", []byte("auth:\n  password: x\n"), http.StatusForbidden},
		// Operator mutation surfaces: allowed (201 for node create, 200 for stats).
		{"operator POST nodes", "POST", "/api/nodes", []byte(`{"host":"1.2.3.4","port":8080,"protocol":"http"}`), http.StatusCreated},
		{"operator GET stats", "GET", "/api/stats", nil, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := do(s, tc.method, tc.target, operatorTok, tc.body)
			assert.Equal(t, tc.want, w.Code, "body: %s", w.Body.String())
		})
	}
}

// TestRBACAdminAllowed asserts that an admin token can reach the admin-only
// surfaces a viewer/operator are rejected from — the positive control for the
// rejection matrices above, so a future over-broad tightening is caught.
func TestRBACAdminAllowed(t *testing.T) {
	s, adminTok, _, _ := rbacTestServer(t)

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   []byte
		want   int
	}{
		{"admin GET config export secrets", "GET", "/api/config/export?include_secrets=true", nil, http.StatusOK},
		{"admin GET entry keys", "GET", "/api/entry/keys", nil, http.StatusOK},
		{"admin GET users", "GET", "/api/users", nil, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := do(s, tc.method, tc.target, adminTok, tc.body)
			assert.Equal(t, tc.want, w.Code, "body: %s", w.Body.String())
		})
	}
}

// TestRBACConfigExportIsAdminOnly asserts that the entire GET /api/config/export
// path is admin-only (not just the ?include_secrets=true branch): a viewer is
// rejected even on the redacted default export, because the export is still a
// full runtime config snapshot. This pins the C1 GET-branch tightening.
func TestRBACConfigExportIsAdminOnly(t *testing.T) {
	s, adminTok, _, viewerTok := rbacTestServer(t)

	// Viewer is rejected on both the redacted and the secrets-bearing export.
	wRedacted := do(s, "GET", "/api/config/export", viewerTok)
	assert.Equal(t, http.StatusForbidden, wRedacted.Code, "redacted export is admin-only; body: %s", wRedacted.Body.String())
	wSecrets := do(s, "GET", "/api/config/export?include_secrets=true", viewerTok)
	assert.Equal(t, http.StatusForbidden, wSecrets.Code, "secrets export is admin-only; body: %s", wSecrets.Body.String())

	// Admin can reach both.
	for _, q := range []string{"", "?include_secrets=true"} {
		w := do(s, "GET", "/api/config/export"+q, adminTok)
		assert.Equal(t, http.StatusOK, w.Code, "admin export%s; body: %s", q, w.Body.String())
	}
}
