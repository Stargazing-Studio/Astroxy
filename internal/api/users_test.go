package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// TestChangePasswordRevokesTargetUserSessionsOnly is the regression guard for
// F3: handleChangePassword must call InvalidateUserSessions for the target
// user after persisting the new hash, so any outstanding session for that user
// (including the admin's own token used to drive the reset) is dropped. A
// session for a DIFFERENT user must survive — InvalidateUserSessions scopes
// revocation to the named username and must not touch unrelated sessions.
//
// The test seeds two RBAC users (target + bystander), mints a session for each,
// confirms both work, resets the target's password via the admin surface, then
// asserts the target's token is now rejected (401) while the bystander's token
// is still accepted (200). The bootstrap admin token used to drive the reset
// is itself minted under username "admin", so it is also revoked by the
// InvalidateUserSessions("admin") call inside handleChangePassword — we mint a
// fresh admin token AFTER the reset to verify the bystander survives.
func TestChangePasswordRevokesTargetUserSessionsOnly(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()

	// Seed two RBAC users with known passwords.
	seedRBACUser := func(username, password string) store.User {
		hash, err := store.HashPassword(password)
		require.NoError(t, err)
		u := store.User{
			ID:           store.UserID(username),
			Username:     username,
			PasswordHash: hash,
			Role:         store.RoleOperator,
			CreatedAt:    time.Now(),
		}
		require.NoError(t, st.SaveUser(ctx, u))
		return u
	}
	target := seedRBACUser("alice", "alice-old-pw")
	seedRBACUser("bob", "bob-pw")

	// Mint a session for each via IssueSession (bypasses the login + 2FA dance
	// — we are exercising the revocation side of handleChangePassword, not the
	// login flow). IssueSession records the username on the session, which is
	// what InvalidateUserSessions scans against.
	targetTok, _ := a.IssueSession(target.Username, string(store.RoleOperator), false)
	bystanderTok, _ := a.IssueSession("bob", string(store.RoleOperator), false)
	require.NotEmpty(t, targetTok)
	require.NotEmpty(t, bystanderTok)

	// Both tokens must work on a protected route before the reset.
	w := do(s, "GET", "/api/stats", targetTok)
	require.Equal(t, http.StatusOK, w.Code, "target token works before reset; body: %s", w.Body.String())
	w = do(s, "GET", "/api/stats", bystanderTok)
	require.Equal(t, http.StatusOK, w.Code, "bystander token works before reset; body: %s", w.Body.String())

	// Bootstrap admin token drives the reset. newServer mints the bootstrap
	// admin under username "admin", and the /api/users surface is admin-only.
	adminTok := loginOK(t, s)

	// Reset the target's password. handleChangePassword persists the new hash
	// and calls InvalidateUserSessions("alice"), dropping every session whose
	// bound username is "alice". The bystander ("bob") is untouched.
	body := `{"new_password":"alice-new-pw"}`
	w = do(s, "POST", "/api/users/"+target.ID+"/change-password", adminTok, []byte(body))
	require.Equal(t, http.StatusOK, w.Code, "change-password body: %s", w.Body.String())
	var resp struct {
		OK bool `json:"ok"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.OK, "change-password returns ok:true")

	// The target's session must now be revoked: a request with the old token
	// is rejected. This is the core of F3 — a compromised session must not
	// survive a password rotation.
	w = do(s, "GET", "/api/stats", targetTok)
	assert.Equal(t, http.StatusUnauthorized, w.Code,
		"target token must be revoked after password change; body: %s", w.Body.String())

	// The bystander's session must still work. InvalidateUserSessions scopes
	// revocation to the target username; a mass-revocation bug would fail here.
	w = do(s, "GET", "/api/stats", bystanderTok)
	assert.Equal(t, http.StatusOK, w.Code,
		"bystander token must survive another user's password change; body: %s", w.Body.String())

	// The target must be able to log in with the NEW password (the persisted
	// hash was updated, and the session revocation does not corrupt the user
	// record). This confirms the reset is effective AND the user is not locked
	// out of their own account by the revocation.
	w = do(s, "POST", "/api/auth/login", "", []byte(`{"username":"alice","password":"alice-new-pw"}`))
	require.Equal(t, http.StatusOK, w.Code, "target can log in with new password; body: %s", w.Body.String())
	var login struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&login))
	require.NotEmpty(t, login.Token)
	// The fresh token must work.
	w = do(s, "GET", "/api/stats", login.Token)
	assert.Equal(t, http.StatusOK, w.Code, "fresh target token works after re-login; body: %s", w.Body.String())
}

// TestChangePasswordStampsPasswordChangedAt is a tighter companion to the
// revocation test: handleChangePassword must set User.PasswordChangedAt so the
// store record reflects when the rotation happened. The field is what future
// session-issuance paths stamp onto sessions to enable per-user revocation
// without scanning the whole token map. Zero means "never changed / legacy",
// so after a reset it must be non-zero.
func TestChangePasswordStampsPasswordChangedAt(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()

	hash, err := store.HashPassword("original")
	require.NoError(t, err)
	u := store.User{
		ID:           store.UserID("carol"),
		Username:     "carol",
		PasswordHash: hash,
		Role:         store.RoleOperator,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, st.SaveUser(ctx, u))

	before := time.Now().Add(-time.Second)
	adminTok := loginOK(t, s)
	w := do(s, "POST", "/api/users/"+u.ID+"/change-password", adminTok, []byte(`{"new_password":"rotated"}`))
	require.Equal(t, http.StatusOK, w.Code, "change-password body: %s", w.Body.String())

	updated, err := st.GetUserByUsername(ctx, "carol")
	require.NoError(t, err)
	assert.True(t, updated.PasswordChangedAt.After(before),
		"PasswordChangedAt must be stamped to ~now on password change; got %v", updated.PasswordChangedAt)
	// The hash must actually change (the new password verifies, the old one does not).
	assert.True(t, store.VerifyPassword(updated.PasswordHash, "rotated"),
		"new password must verify against the stored hash")
	assert.False(t, store.VerifyPassword(updated.PasswordHash, "original"),
		"old password must no longer verify")
}

// TestDisableUserRevokesSessions is the regression guard for F1: when an
// admin disables a user via PUT /api/users/{id} with {disabled: true}, the
// user's outstanding sessions must be revoked (InvalidateUserSessions) so the
// disabled user's live token stops working immediately. authMiddleware only
// re-validates the token via Validate + SessionFor; it does NOT re-resolve the
// user from the store or re-check u.Disabled, so without this revocation a
// disabled user's token keeps working until natural expiry. A bystander user
// who is not disabled must keep their session.
func TestDisableUserRevokesSessions(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()

	// Seed two RBAC users: the target (alice) will be disabled, the bystander
	// (bob) is untouched.
	seedRBACUser := func(username, password string) store.User {
		hash, err := store.HashPassword(password)
		require.NoError(t, err)
		u := store.User{
			ID:           store.UserID(username),
			Username:     username,
			PasswordHash: hash,
			Role:         store.RoleOperator,
			CreatedAt:    time.Now(),
		}
		require.NoError(t, st.SaveUser(ctx, u))
		return u
	}
	target := seedRBACUser("alice", "alice-pw")
	seedRBACUser("bob", "bob-pw")

	// Mint a session for each. IssueSession records the username on the
	// session, which is what InvalidateUserSessions scans against.
	targetTok, _ := a.IssueSession(target.Username, string(store.RoleOperator), false)
	bystanderTok, _ := a.IssueSession("bob", string(store.RoleOperator), false)
	require.NotEmpty(t, targetTok)
	require.NotEmpty(t, bystanderTok)

	// Both tokens must work before the disable.
	w := do(s, "GET", "/api/stats", targetTok)
	require.Equal(t, http.StatusOK, w.Code, "target token works before disable; body: %s", w.Body.String())
	w = do(s, "GET", "/api/stats", bystanderTok)
	require.Equal(t, http.StatusOK, w.Code, "bystander token works before disable; body: %s", w.Body.String())

	// Admin drives the disable.
	adminTok := loginOK(t, s)
	w = do(s, "PUT", "/api/users/"+target.ID, adminTok, []byte(`{"disabled":true}`))
	require.Equal(t, http.StatusOK, w.Code, "disable body: %s", w.Body.String())
	var resp struct {
		Disabled bool `json:"disabled"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.Disabled, "user is now disabled")

	// The target's session must now be revoked: a request with the old token
	// is rejected. This is the core of F1 — a disabled user's live token must
	// not keep working until natural expiry.
	w = do(s, "GET", "/api/stats", targetTok)
	assert.Equal(t, http.StatusUnauthorized, w.Code,
		"target token must be revoked after disable; body: %s", w.Body.String())

	// The bystander's session must still work. InvalidateUserSessions scopes
	// revocation to the target username.
	w = do(s, "GET", "/api/stats", bystanderTok)
	assert.Equal(t, http.StatusOK, w.Code,
		"bystander token must survive another user being disabled; body: %s", w.Body.String())

	// The disabled user must NOT be able to log in (the login path rejects
	// disabled accounts before issuing a token).
	w = do(s, "POST", "/api/auth/login", "", []byte(`{"username":"alice","password":"alice-pw"}`))
	assert.Equal(t, http.StatusForbidden, w.Code,
		"disabled user must not be able to log in; body: %s", w.Body.String())
}

// TestReEnableUserDoesNotRevokeSessions verifies the F1 guard: a re-enable
// (PUT with {disabled: false}) must NOT revoke sessions, because re-enable is
// not a security-relevant event. Only a disable transition revokes. This
// guards against churning sessions for innocuous updates.
func TestReEnableUserDoesNotRevokeSessions(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()

	hash, err := store.HashPassword("alice-pw")
	require.NoError(t, err)
	u := store.User{
		ID:           store.UserID("alice"),
		Username:     "alice",
		PasswordHash: hash,
		Role:         store.RoleOperator,
		Disabled:     true,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, st.SaveUser(ctx, u))

	// Mint a session. In a real re-enable flow the user would log in fresh,
	// but we only need to assert the session survives a re-enable PUT.
	tok, _ := a.IssueSession("alice", string(store.RoleOperator), false)
	require.NotEmpty(t, tok)

	// Re-enable the user. This must NOT revoke the session.
	adminTok := loginOK(t, s)
	w := do(s, "PUT", "/api/users/"+u.ID, adminTok, []byte(`{"disabled":false}`))
	require.Equal(t, http.StatusOK, w.Code, "re-enable body: %s", w.Body.String())

	// The session minted before the re-enable must still work. (It was
	// minted directly via IssueSession, bypassing the login disabled-check.)
	w = do(s, "GET", "/api/stats", tok)
	assert.Equal(t, http.StatusOK, w.Code,
		"re-enable must not revoke outstanding sessions; body: %s", w.Body.String())
}

// TestRoleEditDoesNotRevokeSessions verifies the F1 guard: a plain role edit
// (PUT with {role: "viewer"}, no disabled field) must NOT revoke sessions,
// because a role change is not a disable transition. This guards against
// churning sessions for innocuous updates.
func TestRoleEditDoesNotRevokeSessions(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()

	hash, err := store.HashPassword("alice-pw")
	require.NoError(t, err)
	u := store.User{
		ID:           store.UserID("alice"),
		Username:     "alice",
		PasswordHash: hash,
		Role:         store.RoleOperator,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, st.SaveUser(ctx, u))

	// Mint a session for alice.
	tok, _ := a.IssueSession("alice", string(store.RoleOperator), false)
	require.NotEmpty(t, tok)

	// Change alice's role to viewer (no disabled field). This must NOT revoke
	// the session — only a disable transition revokes.
	adminTok := loginOK(t, s)
	w := do(s, "PUT", "/api/users/"+u.ID, adminTok, []byte(`{"role":"viewer"}`))
	require.Equal(t, http.StatusOK, w.Code, "role edit body: %s", w.Body.String())

	// The session minted before the role edit must still work. (The role
	// change is not applied retroactively to the existing session — that is
	// a separate concern; here we only assert the session is not revoked.)
	w = do(s, "GET", "/api/stats", tok)
	assert.Equal(t, http.StatusOK, w.Code,
		"role edit must not revoke outstanding sessions; body: %s", w.Body.String())
}

// TestDeleteUserRevokesSessions is the regression guard for F1: when an admin
// deletes a user via DELETE /api/users/{id}, the user's outstanding sessions
// must be revoked (InvalidateUserSessions) so the deleted user's live token
// stops working immediately. authMiddleware only re-validates the token; it
// does NOT re-resolve the user from the store, so without this revocation a
// deleted user's token keeps working until natural expiry.
func TestDeleteUserRevokesSessions(t *testing.T) {
	s, st, _, a := newServer(t)
	ctx := context.Background()

	// Seed the target user (a non-admin so the last-admin guard does not
	// block the delete).
	hash, err := store.HashPassword("alice-pw")
	require.NoError(t, err)
	target := store.User{
		ID:           store.UserID("alice"),
		Username:     "alice",
		PasswordHash: hash,
		Role:         store.RoleOperator,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, st.SaveUser(ctx, target))

	// Mint a session for alice. The username on the session is what
	// InvalidateUserSessions scans against.
	tok, _ := a.IssueSession("alice", string(store.RoleOperator), false)
	require.NotEmpty(t, tok)

	// The session must work before the delete.
	w := do(s, "GET", "/api/stats", tok)
	require.Equal(t, http.StatusOK, w.Code, "token works before delete; body: %s", w.Body.String())

	// Admin drives the delete.
	adminTok := loginOK(t, s)
	w = do(s, "DELETE", "/api/users/"+target.ID, adminTok)
	require.Equal(t, http.StatusNoContent, w.Code, "delete body: %s", w.Body.String())

	// The deleted user's session must now be revoked: a request with the old
	// token is rejected. This is the core of F1 — a deleted user's live token
	// must not keep working until natural expiry.
	w = do(s, "GET", "/api/stats", tok)
	assert.Equal(t, http.StatusUnauthorized, w.Code,
		"deleted user's token must be revoked; body: %s", w.Body.String())
}
