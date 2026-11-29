package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	return seed2FAUserN(t, s, st, "alpha-bravo-charlie")
}

// seed2FAUserN creates a managed RBAC user with a known TOTP secret, 2FA
// enabled, and n DISTINCT known backup codes (plaintext forms returned in the
// order matching the hashes). It is the multi-code variant of seed2FAUser,
// used by the F2 same-challenge/different-backup-codes concurrency test which
// needs two different valid backup codes for the same user.
func seed2FAUserN(t *testing.T, s *Server, st store.Store, plaintextCodes ...string) (secret string, backupPlaintext []string) {
	t.Helper()
	secret, err := auth.GenerateSecret()
	require.NoError(t, err)

	hashes := make([]string, 0, len(plaintextCodes))
	for _, plain := range plaintextCodes {
		h, herr := store.HashBackupCode(plain)
		require.NoError(t, herr)
		hashes = append(hashes, h)
	}

	pw, err := store.HashPassword("pw")
	require.NoError(t, err)

	require.NoError(t, st.SaveUser(context.Background(), store.User{
		ID:           "u-2fa",
		Username:     "2fa-user",
		PasswordHash: pw,
		Role:         store.RoleAdmin,
		TotpSecret:   secret,
		TotpEnabled:  true,
		BackupCodes:  hashes,
		CreatedAt:    time.Now(),
	}))
	return secret, plaintextCodes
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
		Requires2FA    bool   `json:"requires_2fa"`
		ChallengeToken string `json:"challenge_token"`
		Token          string `json:"token"`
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

// Test2FACodeRateLimit verifies the P1 fix: POST /api/auth/login/2fa is gated
// by the same per-IP exponential-backoff lockout as POST /api/auth/login. An
// attacker who obtained a valid challenge token (e.g. via a phished password)
// must NOT be able to submit unlimited 6-digit TOTP guesses — after
// maxAuthFailuresBeforeLock wrong codes from one IP, the next POST
// /api/auth/login/2fa returns 429 (not 401) with a Retry-After header, before
// the TOTP code is even probed.
//
// The test mirrors TestLoginRateLimitReturns429 in security_test.go: it drives
// failures via a fixed-IP RemoteAddr, reuses the same threshold
// (maxAuthFailuresBeforeLock, mirrored from auth.maxFailuresBeforeLock), and
// asserts the lockout response shape rather than sleeping on wall-clock time
// (the limiter uses the Authenticator's clock, which is real time but the
// lockout is armed deterministically by the failure count alone).
func Test2FACodeRateLimit(t *testing.T) {
	s, st, _, _ := newServer(t)
	secret, _ := seed2FAUser(t, s, st)

	// Step 1: password login for the TotpEnabled user yields a challenge token.
	const clientIP = "203.0.113.42" // fixed IP so the per-IP lockout triggers
	step1Login := func() string {
		r := httptest.NewRequest("POST", "/api/auth/login",
			strings.NewReader(`{"username":"2fa-user","password":"pw"}`))
		r.RemoteAddr = clientIP + ":1111"
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, "step 1 login body: %s", w.Body.String())
		var resp struct {
			Requires2FA    bool   `json:"requires_2fa"`
			ChallengeToken string `json:"challenge_token"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		require.True(t, resp.Requires2FA)
		require.NotEmpty(t, resp.ChallengeToken)
		return resp.ChallengeToken
	}

	// Submit a wrong 2FA code from the fixed IP. A code far outside the
	// ±totpSkew window (2 minutes in the past) is guaranteed invalid.
	submit2FA := func(challenge string) *httptest.ResponseRecorder {
		wrong, err := auth.Code(secret, time.Now().Add(-2*time.Minute))
		require.NoError(t, err)
		body := `{"challenge_token":"` + challenge + `","code":"` + wrong + `"}`
		r := httptest.NewRequest("POST", "/api/auth/login/2fa", strings.NewReader(body))
		r.RemoteAddr = clientIP + ":2222"
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}

	// Burn through (maxAuthFailuresBeforeLock - 1) wrong codes: still 401, and
	// the challenge is peeked (not consumed) so we can keep reusing it. The
	// lockout threshold is exactly maxAuthFailuresBeforeLock, so the
	// (maxAuthFailuresBeforeLock)th wrong code is the one that arms the lock;
	// we then assert the NEXT request returns 429.
	challenge := step1Login()
	for i := 0; i < maxAuthFailuresBeforeLock; i++ {
		w := submit2FA(challenge)
		require.Equal(t, http.StatusUnauthorized, w.Code,
			"attempt %d: wrong code should be 401, not yet locked; body: %s", i, w.Body.String())
	}

	// The next 2FA attempt from the same IP must be 429 (locked out), NOT 401.
	// The handler returns 429 before consulting the challenge or the TOTP code,
	// so the brute-force surface is closed past the threshold. Reuse the same
	// challenge (still valid: wrong-code attempts do not consume it) to prove
	// the lockout gates even a valid challenge.
	w := submit2FA(challenge)
	require.Equal(t, http.StatusTooManyRequests, w.Code,
		"after %d wrong 2FA codes the IP must be locked (429), not 401; body: %s",
		maxAuthFailuresBeforeLock, w.Body.String())
	retry := w.Header().Get("Retry-After")
	require.NotEmpty(t, retry, "Retry-After header must be set on 429")
	n, err := strconv.Atoi(retry)
	require.NoError(t, err)
	assert.Greater(t, n, 0, "Retry-After must be a positive number of seconds")

	// The lockout is per-IP: a different IP can still complete 2FA normally,
	// proving the gate targets the brute-forcing attacker, not the user.
	const otherIP = "198.51.100.7"
	code, err := auth.Code(secret, time.Now())
	require.NoError(t, err)
	r := httptest.NewRequest("POST", "/api/auth/login",
		strings.NewReader(`{"username":"2fa-user","password":"pw"}`))
	r.RemoteAddr = otherIP + ":3333"
	w2 := httptest.NewRecorder()
	s.Router().ServeHTTP(w2, r)
	require.Equal(t, http.StatusOK, w2.Code, "other IP step 1 body: %s", w2.Body.String())
	var step1Other struct {
		ChallengeToken string `json:"challenge_token"`
	}
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&step1Other))
	require.NotEmpty(t, step1Other.ChallengeToken)
	r2 := httptest.NewRequest("POST", "/api/auth/login/2fa",
		strings.NewReader(`{"challenge_token":"`+step1Other.ChallengeToken+`","code":"`+code+`"}`))
	r2.RemoteAddr = otherIP + ":4444"
	w3 := httptest.NewRecorder()
	s.Router().ServeHTTP(w3, r2)
	require.Equal(t, http.StatusOK, w3.Code,
		"different IP must not be locked; 2FA should succeed; body: %s", w3.Body.String())
}

// Test2FABackupCodeTOCTOUConcurrent is the regression guard for F2: the backup-
// code revoke step in handleLogin2FA is now guarded by a per-user mutex with
// a re-read under the lock (handlers.go userLock). Before the fix, two
// concurrent requests submitting the SAME one-time backup code could both
// pass VerifyBackupCode before either persisted the revoked slice, spending
// the single-use code twice (a classic verify-then-revoke TOCTOU). With the
// per-user lock + re-read, exactly one of the two concurrent requests must
// succeed (200 + session) and the other must fail (401, "backup code already
// used"); the BackupCodes slice must shrink by exactly one (not zero, not
// two).
//
// The test fires the two requests in parallel goroutines, each with its own
// challenge token (challenges are not shareable: ConsumeChallenge deletes
// them), both submitting the same backup-code plaintext. The per-IP lockout
// is not a factor here because both requests come from the same test IP and
// only the winning request records a "bad-2fa-code" failure (the loser
// records one too, but that's at most 2 failures — under the
// maxAuthFailuresBeforeLock=5 threshold).
func Test2FABackupCodeTOCTOUConcurrent(t *testing.T) {
	s, st, _, _ := newServer(t)
	_, plain := seed2FAUser(t, s, st)

	// Two challenges for the same user. handleLogin2FA consumes the challenge
	// on a successful verify, so each concurrent request needs its own.
	mkChallenge := func() string {
		w := do(s, "POST", "/api/auth/login", "", []byte(`{"username":"2fa-user","password":"pw"}`))
		require.Equal(t, http.StatusOK, w.Code, "login body: %s", w.Body.String())
		var resp struct {
			ChallengeToken string `json:"challenge_token"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		require.NotEmpty(t, resp.ChallengeToken)
		return resp.ChallengeToken
	}
	ch1 := mkChallenge()
	ch2 := mkChallenge()

	// Before use, exactly one backup code is present.
	u, err := st.GetUserByUsername(context.Background(), "2fa-user")
	require.NoError(t, err)
	require.Len(t, u.BackupCodes, 1, "seeded with one backup code")

	// Fire two concurrent 2FA submits with the SAME backup code.
	var wg sync.WaitGroup
	var r1, r2 *httptest.ResponseRecorder
	wg.Add(2)
	go func() {
		defer wg.Done()
		r1 = do(s, "POST", "/api/auth/login/2fa", "",
			[]byte(`{"challenge_token":"`+ch1+`","code":"`+plain[0]+`"}`))
	}()
	go func() {
		defer wg.Done()
		r2 = do(s, "POST", "/api/auth/login/2fa", "",
			[]byte(`{"challenge_token":"`+ch2+`","code":"`+plain[0]+`"}`))
	}()
	wg.Wait()
	require.NotNil(t, r1)
	require.NotNil(t, r2)

	// Exactly one must succeed (200), the other must fail (401). Order is not
	// deterministic; sort the codes to assert the invariant.
	codes := []int{r1.Code, r2.Code}
	sort.Ints(codes)
	assert.Equal(t, []int{http.StatusOK, http.StatusUnauthorized}, codes,
		"exactly one concurrent request must succeed; got %d and %d (bodies: %q / %q)",
		r1.Code, r2.Code, r1.Body.String(), r2.Body.String())

	// The used backup code must have been revoked exactly once: the slice is
	// now empty. Before the fix it could be empty AND both succeed, or the
	// slice could survive (zero revokes) if both lost the race in the wrong
	// order — either way the invariant "exactly one revoke" was broken.
	u, err = st.GetUserByUsername(context.Background(), "2fa-user")
	require.NoError(t, err)
	assert.Empty(t, u.BackupCodes, "the single backup code must be revoked exactly once")
}

// Test2FASameChallengeDifferentBackupCodesConcurrent is the regression guard
// for the F2 atomic-challenge-consume fix: two concurrent requests that present
// the SAME challenge token but TWO DIFFERENT valid backup codes for the same
// user must result in exactly ONE session (200) and one 401, and the user's
// BackupCodes slice must shrink by exactly ONE (only the winner's backup code
// is revoked; the loser's survives because ConsumeChallengeIf gates the revoke).
//
// Before the F2 fix, the challenge was consumed AFTER IssueSession (or not at
// all under the lock), so two concurrent requests with the same challenge and
// different valid backup codes could BOTH verify, BOTH revoke their own backup
// code, and BOTH mint a session — spending two one-time codes and issuing two
// sessions against a single challenge. The fix moves ConsumeChallengeIf BEFORE
// the backup-code revoke (and before IssueSession), still under the per-user
// lock, so only the first caller wins the challenge; the loser 401s without
// revoking its backup code.
//
// The test loops 10x internally to stress the race window. Each iteration uses
// a fresh user record (to reset BackupCodes) and a fresh challenge.
func Test2FASameChallengeDifferentBackupCodesConcurrent(t *testing.T) {
	for iter := 0; iter < 10; iter++ {
		s, st, _, _ := newServer(t)
		// Seed TWO distinct known backup codes for the same user. The TOTP
		// secret is unused here — both requests submit backup codes, so they
		// skip the TOTP branch and hit VerifyBackupCode.
		_, plains := seed2FAUserN(t, s, st, "code-one-aaaa", "code-two-bbbb")
		require.Len(t, plains, 2)

		// A SINGLE challenge token, shared by both concurrent requests.
		w := do(s, "POST", "/api/auth/login", "", []byte(`{"username":"2fa-user","password":"pw"}`))
		require.Equal(t, http.StatusOK, w.Code, "login body: %s", w.Body.String())
		var step1 struct {
			ChallengeToken string `json:"challenge_token"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&step1))
		sharedChallenge := step1.ChallengeToken
		require.NotEmpty(t, sharedChallenge)

		// Before use, exactly two backup codes are present.
		u, err := st.GetUserByUsername(context.Background(), "2fa-user")
		require.NoError(t, err)
		require.Len(t, u.BackupCodes, 2, "iter %d: seeded with two backup codes", iter)

		// Fire two concurrent 2FA submits with the SAME challenge but DIFFERENT
		// backup codes.
		var wg sync.WaitGroup
		var r1, r2 *httptest.ResponseRecorder
		wg.Add(2)
		go func() {
			defer wg.Done()
			r1 = do(s, "POST", "/api/auth/login/2fa", "",
				[]byte(`{"challenge_token":"`+sharedChallenge+`","code":"`+plains[0]+`"}`))
		}()
		go func() {
			defer wg.Done()
			r2 = do(s, "POST", "/api/auth/login/2fa", "",
				[]byte(`{"challenge_token":"`+sharedChallenge+`","code":"`+plains[1]+`"}`))
		}()
		wg.Wait()
		require.NotNil(t, r1)
		require.NotNil(t, r2)

		// Exactly one must succeed (200), the other must fail (401). Order is
		// not deterministic; sort the codes to assert the invariant.
		codes := []int{r1.Code, r2.Code}
		sort.Ints(codes)
		assert.Equal(t, []int{http.StatusOK, http.StatusUnauthorized}, codes,
			"iter %d: exactly one concurrent request must succeed; got %d and %d (bodies: %q / %q)",
			iter, r1.Code, r2.Code, r1.Body.String(), r2.Body.String())

		// The BackupCodes slice must have shrunk by EXACTLY one (2 -> 1), not
		// zero (loser must not revoke) and not two (only one session was
		// minted). Before the F2 fix, both requests could revoke their own
		// backup code because the revoke happened before the challenge was
		// consumed; the fix gates the revoke on ConsumeChallengeIf succeeding.
		u, err = st.GetUserByUsername(context.Background(), "2fa-user")
		require.NoError(t, err)
		assert.Len(t, u.BackupCodes, 1,
			"iter %d: exactly one backup code must be revoked (2 -> 1); got %d",
			iter, len(u.BackupCodes))
	}
}
