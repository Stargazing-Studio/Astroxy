package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// subMetaSubToken drives the public /api/sub/meta route with the given bearer
// token and returns the subToken value it echoed back.
func subMetaSubToken(t *testing.T, s *Server, token string) string {
	t.Helper()
	w := do(s, "GET", "/api/sub/meta", token)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var meta struct {
		SubToken string `json:"subToken"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&meta))
	return meta.SubToken
}

// TestEchoSubTokenUsesCurrentRole is the regression guard for the sub_token
// leak: /api/sub/meta is public, so echoSubToken re-resolves the session and
// must gate on the user's CURRENT role/disabled state (like authMiddleware),
// not the role baked into the token at login time. Otherwise an admin demoted
// to viewer, or a disabled account, keeps harvesting the real subToken until
// the token expires.
func TestEchoSubTokenUsesCurrentRole(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()

	require.NoError(t, st.SaveUser(ctx, store.User{
		ID:       store.UserID("exadmin"),
		Username: "exadmin",
		Role:     store.RoleAdmin,
	}))

	// A token minted while the account was admin still carries role=admin.
	tok, _ := a.IssueSession("exadmin", string(store.RoleAdmin), false)
	assert.Equal(t, testSubToken, subMetaSubToken(t, s, tok),
		"an admin session must receive the real subToken")

	// Demote the stored account. The login-time role baked into the token is now
	// stale; the public route must re-read the current role before echoing.
	u, err := st.GetUserByUsername(ctx, "exadmin")
	require.NoError(t, err)
	u.Role = store.RoleViewer
	require.NoError(t, st.SaveUser(ctx, u))
	assert.Empty(t, subMetaSubToken(t, s, tok),
		"a demoted ex-admin must NOT receive the subToken")

	// A disabled account is denied even when its stored role is still admin.
	u.Role = store.RoleAdmin
	u.Disabled = true
	require.NoError(t, st.SaveUser(ctx, u))
	assert.Empty(t, subMetaSubToken(t, s, tok),
		"a disabled admin must NOT receive the subToken")

	// Compatibility: a session with no identity (legacy password-only token)
	// keeps the old behavior and still receives the subToken.
	legacy, _ := a.IssueSession("", "", false)
	assert.Equal(t, testSubToken, subMetaSubToken(t, s, legacy),
		"an identity-less legacy session keeps the compatibility behavior")
}
