package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// seed2FAUser creates a managed RBAC user with a known TOTP secret and 2FA
// enabled, so the 2FA login flow can be exercised end-to-end without going
// through the two-phase enable-2fa endpoint. The plaintext secret is returned
// so the test can compute a valid code via auth.Code. A set of backup codes is
// also seeded (hashed) for the backup-code tests; the plaintext forms are
// returned in the order matching the hashes.
func seed2FAUser(t *testing.T, s *Server, st store.Store) (secret string, backupPlaintext []string) {
	t.Helper()
	secret, err := auth.GenerateSecret()
	require.NoError(t, err)

	// One bcrypt-hashed backup code whose plaintext we know, so the one-time-use
	// + revoke test can assert both the successful first use and the rejected
	// second use.
	const plain = "alpha-bravo-charlie"
	h, err := store.HashBackupCode(plain)
	require.NoError(t, err)

	pw, err := store.HashPassword("pw")
	require.NoError(t, err)

	require.NoError(t, st.SaveUser(context.Background(), store.User{
		ID:           "u-2fa",
		Username:     "2fa-user",
		PasswordHash: pw,
		Role:         store.RoleAdmin,
		TotpSecret:   secret,
		TotpEnabled:  true,
		BackupCodes:  []string{h},
		CreatedAt:    time.Now(),
	}))
	return secret, []string{plain}
}

// Test2FAEndToEnd is the regression guard for the two-step 2FA login flow
// (handlers.go: handleLogin TotpEnabled branch -> handleLogin2FA). A
// TotpEnabled user must NOT receive a session at /api/auth/login; instead they
// get {requires_2fa: true, challenge_token}, and only a valid TOTP code at
// /api/auth/login/2fa mints a session that works on a protected route. A wrong
// code must NOT consume the challenge (the user can retry within the TTL).
func Test2FAEndToEnd(t *testing.T) {
	s, st, _, _ := newServer(t)
	secret, _ := seed2FAUser(t, s, st)

	// Step 1: password-only login for a TotpEnabled user returns the challenge.
	w := do(s, "POST", "/api/auth/login", "", []byte(`{"username":"2fa-user","password":"pw"}`))
	require.Equal(t, http.StatusOK, w.Code, "login body: %s", w.Body.String())
	var step1 struct {
		Requires2FA   bool   `json:"requires_2fa"`
		ChallengeToken string `json:"challenge_token"`
		Token         string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&step1))
	assert.True(t, step1.Requires2FA, "TotpEnabled user must get requires_2fa=true")
	assert.NotEmpty(t, step1.ChallengeToken, "challenge token must be issued")
	assert.Empty(t, step1.Token, "no session token at the first step")

	// A wrong code must be rejected but must NOT consume the challenge.
	wrong, err := auth.Code(secret, time.Now().Add(-2*time.Minute))
	require.NoError(t, err)
	w = do(s, "POST", "/api/auth/login/2fa", "", []byte(`{"challenge_token":"`+step1.ChallengeToken+`","code":"`+wrong+`"}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "wrong code rejected; body: %s", w.Body.String())

	// Step 2: the same challenge still accepts a valid code (the wrong attempt
	// did not burn it — the challenge is peeked, not consumed, on failure).
	code, err := auth.Code(secret, time.Now())
	require.NoError(t, err)
	w = do(s, "POST", "/api/auth/login/2fa", "", []byte(`{"challenge_token":"`+step1.ChallengeToken+`","code":"`+code+`"}`))
	require.Equal(t, http.StatusOK, w.Code, "2fa body: %s", w.Body.String())
	var step2 struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&step2))
	require.NotEmpty(t, step2.Token, "session token minted on 2FA success")

	// The minted session must work on a protected route.
	w = do(s, "GET", "/api/stats", step2.Token)
	assert.Equal(t, http.StatusOK, w.Code, "2FA session works on /api/stats; body: %s", w.Body.String())

	// The challenge must NOT be replayable to mint a second session. A second
	// valid code against the now-consumed challenge must 401.
	code2, err := auth.Code(secret, time.Now())
	require.NoError(t, err)
	w = do(s, "POST", "/api/auth/login/2fa", "", []byte(`{"challenge_token":"`+step1.ChallengeToken+`","code":"`+code2+`"}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "consumed challenge must not replay; body: %s", w.Body.String())
}

// Test2FABackupCodeOneTimeUse is the regression guard for the backup-code path
// in handleLogin2FA: a backup code is one-time, so a successful use must (a)
// issue a session and (b) revoke the used hash from the user's BackupCodes
// slice, so re-using the SAME plaintext code immediately 401s. Before the fix
// a backup code could be replayed indefinitely (the revoke step was missing).
func Test2FABackupCodeOneTimeUse(t *testing.T) {
	s, st, _, _ := newServer(t)
	_, plain := seed2FAUser(t, s, st)

	// Step 1: get a challenge.
	w := do(s, "POST", "/api/auth/login", "", []byte(`{"username":"2fa-user","password":"pw"}`))
	require.Equal(t, http.StatusOK, w.Code, "login body: %s", w.Body.String())
	var step1 struct {
		ChallengeToken string `json:"challenge_token"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&step1))
	require.NotEmpty(t, step1.ChallengeToken)

	// Before use, the user has exactly 1 backup code.
	u, err := st.GetUserByUsername(context.Background(), "2fa-user")
	require.NoError(t, err)
	require.Len(t, u.BackupCodes, 1, "seeded with one backup code")

	// Step 2: complete 2FA with the backup code (NOT a TOTP code). The handler
	// tries TOTP first, falls through to VerifyBackupCode, matches, revokes.
	w = do(s, "POST", "/api/auth/login/2fa", "", []byte(`{"challenge_token":"`+step1.ChallengeToken+`","code":"`+plain[0]+`"}`))
	require.Equal(t, http.StatusOK, w.Code, "backup code accepted; body: %s", w.Body.String())
	var step2 struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&step2))
	require.NotEmpty(t, step2.Token)

	// The used backup code must have been revoked: the slice shrunk by one.
	u, err = st.GetUserByUsername(context.Background(), "2fa-user")
	require.NoError(t, err)
	assert.Empty(t, u.BackupCodes, "used backup code revoked (slice now empty)")

	// A fresh challenge for re-use of the same plaintext code.
	w = do(s, "POST", "/api/auth/login", "", []byte(`{"username":"2fa-user","password":"pw"}`))
	require.Equal(t, http.StatusOK, w.Code, "login body: %s", w.Body.String())
	require.NoError(t, json.NewDecoder(w.Body).Decode(&step1))
	require.NotEmpty(t, step1.ChallengeToken)

	// Re-using the same backup code must now fail — it was one-time.
	w = do(s, "POST", "/api/auth/login/2fa", "", []byte(`{"challenge_token":"`+step1.ChallengeToken+`","code":"`+plain[0]+`"}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "re-used backup code must be rejected; body: %s", w.Body.String())
}

// Test2FABadChallengeRejected verifies an unknown/garbage challenge token is
// rejected at the first step of handleLogin2FA (LookupChallenge fails) and never
// reaches the user store or the code verify.
func Test2FABadChallengeRejected(t *testing.T) {
	s, _, _, _ := newServer(t)
	w := do(s, "POST", "/api/auth/login/2fa", "", []byte(`{"challenge_token":"does-not-exist","code":"123456"}`))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "bad challenge rejected; body: %s", w.Body.String())
}
