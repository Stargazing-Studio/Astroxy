package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/websocket"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// newCORServer builds a Server whose config carries the given CORS allowlist.
// Auth is enabled so the WS endpoint is reachable only with a token (same as
// production); tests pass ?token=<tok> in the WS URL.
func newCORSServer(t *testing.T, corsOrigins []string) (*Server, *auth.Authenticator) {
	t.Helper()
	st := store.NewMemStore()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "admin"
	cfg.API.CORSOrigins = append([]string(nil), corsOrigins...)
	a := auth.New("admin", auth.WithTTL(time.Hour))
	s := New(st, &fakeScheduler{jobID: "j"}, cfg, filepath.Join(t.TempDir(), "config.yaml"),
		WithAuth(a),
		WithEventBus(eventbus.New()),
	)
	return s, a
}

// doWithOrigin issues a request with an explicit Origin header.
func doWithOrigin(s *Server, method, target, origin, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	return w
}

// --- C2: CORS allowlist -----------------------------------------------------

// TestCORSAllowlistMatchingOrigin verifies that when an allowlist is set, an
// Origin that is on the list receives a reflected Access-Control-Allow-Origin
// header and Access-Control-Allow-Credentials: true (the safe credentialed
// form).
func TestCORSAllowlistMatchingOrigin(t *testing.T) {
	allowed := "http://127.0.0.1:8090"
	s, _ := newCORSServer(t, []string{allowed})
	// /api/health is public so we can exercise CORS without auth.
	w := doWithOrigin(s, "GET", "/api/health", allowed, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, allowed, w.Header().Get("Access-Control-Allow-Origin"),
		"matching origin must be reflected")
	assert.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"),
		"allowlist must enable credentials (safe: finite list, never *)")
}

// TestCORSAllowlistNonMatchingOrigin verifies that an Origin NOT on the
// allowlist does not receive a reflected Access-Control-Allow-Origin header.
// go-chi/cors leaves the header unset for non-matching origins, so the browser
// will block the cross-origin response from reading the API.
func TestCORSAllowlistNonMatchingOrigin(t *testing.T) {
	allowed := "http://127.0.0.1:8090"
	evil := "https://attacker.example"
	s, _ := newCORSServer(t, []string{allowed})
	w := doWithOrigin(s, "GET", "/api/health", evil, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"),
		"non-matching origin must NOT be reflected")
	assert.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"),
		"non-matching origin must NOT receive credentials header")
}

// TestCORSWildcardNoCredentials verifies the backward-compat path: when no
// allowlist is configured, the API falls back to a wildcard policy with
// AllowCredentials: false. This is permissive (any origin can make simple
// requests) but never credentialed, so the session cookie cannot be driven
// cross-site.
func TestCORSWildcardNoCredentials(t *testing.T) {
	s, _ := newCORSServer(t, nil) // empty allowlist → wildcard + no credentials
	w := doWithOrigin(s, "GET", "/api/health", "https://attacker.example", "")
	require.Equal(t, http.StatusOK, w.Code)
	// go-chi/cors with AllowedOrigins: ["*"] reflects "*" on cross-origin.
	assert.Equal(t, "*", w.Header().Get("Access-Control-Allow-Origin"),
		"empty allowlist falls back to wildcard")
	// The crucial invariant: credentials must NOT be enabled together with "*".
	assert.NotEqual(t, "true", w.Header().Get("Access-Control-Allow-Credentials"),
		"wildcard policy must never enable credentials (CSRF vector)")
}

// TestCORSPreflightReflectsAllowlist verifies an OPTIONS preflight from an
// allowed origin is answered with the allowlist headers (so credentialed XHR
// from the SPA can pass its preflight).
func TestCORSPreflightReflectsAllowlist(t *testing.T) {
	allowed := "http://localhost:8090"
	s, _ := newCORSServer(t, []string{allowed})
	r := httptest.NewRequest("OPTIONS", "/api/stats", nil)
	r.Header.Set("Origin", allowed)
	r.Header.Set("Access-Control-Request-Method", "GET")
	r.Header.Set("Access-Control-Request-Headers", "authorization")
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	// go-chi/cors v1.2.2 responds with 200 on preflight (no body); the
	// security-relevant invariant is the echoed allowlist headers, not the
	// exact status code.
	assert.True(t, w.Code == http.StatusNoContent || w.Code == http.StatusOK,
		"preflight should succeed, got %d", w.Code)
	assert.Equal(t, allowed, w.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
}

// --- C3: WebSocket Origin validation ----------------------------------------

// dialWS opens a WS client against the server's /api/ws using a token query
// (browsers cannot set WS headers) and an explicit Origin. It returns the
// resulting *websocket.Conn (nil on handshake failure) + any error.
func dialWS(t *testing.T, s *Server, origin, token string) (*websocket.Conn, error) {
	t.Helper()
	// Spin up the real router on an ephemeral listener so coder/websocket's
	// dialer can complete a real handshake (httptest.Server is required because
	// websocket.Dial dials a real TCP connection).
	srv := httptest.NewServer(s.Router())
	t.Cleanup(srv.Close)
	wsURL := strings.Replace(srv.URL, "http://", "ws://", 1) + "/api/ws?token=" + token
	hdr := http.Header{}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: hdr,
	})
	if c != nil {
		t.Cleanup(func() { c.Close(websocket.StatusNormalClosure, "test done") })
	}
	return c, err
}

// TestWSOriginSameHostAllowed verifies that a WS upgrade whose Origin host
// matches the request host is admitted (coder/websocket always admits
// same-host Origins). We simulate a same-origin browser client by setting the
// Origin to the server's own scheme://host.
func TestWSOriginSameHostAllowed(t *testing.T) {
	s, a := newCORSServer(t, nil) // even with no allowlist, same-host must pass
	tok, _, err := a.Login("admin", false, "127.0.0.1")
	require.NoError(t, err)

	srv := httptest.NewServer(s.Router())
	t.Cleanup(srv.Close)
	wsURL := strings.Replace(srv.URL, "http://", "ws://", 1) + "/api/ws?token=" + tok
	// Same-origin: Origin == srv.URL (scheme://host).
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{srv.URL}},
	})
	require.NoError(t, err, "same-origin WS upgrade should succeed")
	require.NotNil(t, c)
	c.Close(websocket.StatusNormalClosure, "test done")
}

// TestWSOriginCrossSiteRejected verifies that a WS upgrade whose Origin is NOT
// on the CORS allowlist AND does not match the request host is rejected by
// coder/websocket (CSWSH defense). The dial fails with a non-nil error.
func TestWSOriginCrossSiteRejected(t *testing.T) {
	// Allowlist is just the loopback; the attacker origin is foreign.
	s, a := newCORSServer(t, []string{"http://127.0.0.1:8090"})
	tok, _, err := a.Login("admin", false, "127.0.0.1")
	require.NoError(t, err)

	_, err = dialWS(t, s, "https://attacker.example", tok)
	require.Error(t, err, "cross-origin WS upgrade must be rejected")
	// coder/websocket surfaces a 403 on the handshake response.
	assert.True(t,
		strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "origin"),
		"expected origin-rejection error, got: %v", err)
}

// TestWSOriginInAllowlistAllowed verifies that a WS upgrade whose Origin is
// explicitly on the CORS allowlist (but is cross-host) is admitted.
func TestWSOriginInAllowlistAllowed(t *testing.T) {
	// Put a foreign origin on the allowlist so a cross-origin WS upgrade is
	// permitted. We still dial the real server host, so the Origin is
	// cross-host but in the allowlist.
	allowed := "http://localhost:8090"
	s, a := newCORSServer(t, []string{allowed})
	tok, _, err := a.Login("admin", false, "127.0.0.1")
	require.NoError(t, err)

	c, err := dialWS(t, s, allowed, tok)
	require.NoError(t, err, "origin on allowlist should be admitted")
	require.NotNil(t, c)
}

// TestWSInsecureSkipVerifyNeverSet is a structural test: it asserts the WS
// upgrade path builds AcceptOptions with InsecureSkipVerify == false and
// OriginPatterns drawn from the config. This guards against a future regression
// that re-introduces the dangerous InsecureSkipVerify: true (the CSWSH root
// cause).
func TestWSInsecureSkipVerifyNeverSet(t *testing.T) {
	s, _ := newCORSServer(t, []string{"http://127.0.0.1:8090", "http://localhost:8090"})
	r := httptest.NewRequest("GET", "/api/ws", nil)
	opts := s.wsAcceptOptions(r)
	require.NotNil(t, opts)
	assert.False(t, opts.InsecureSkipVerify, "InsecureSkipVerify must never be true (CSWSH vector)")
	assert.NotEmpty(t, opts.OriginPatterns, "OriginPatterns must be seeded from the allowlist")
	// Patterns are lowercased for case-insensitive path.Match.
	for _, p := range opts.OriginPatterns {
		assert.Equal(t, strings.ToLower(p), p, "pattern must be lowercased: %q", p)
	}
}

// TestWSInsecureSkipVerifyNeverSetEvenWithEmptyAllowlist verifies that even
// when the operator leaves the CORS allowlist empty (backward-compat wildcard
// path), the WS upgrade still never sets InsecureSkipVerify.
func TestWSInsecureSkipVerifyNeverSetEvenWithEmptyAllowlist(t *testing.T) {
	s, _ := newCORSServer(t, nil)
	r := httptest.NewRequest("GET", "/api/ws", nil)
	opts := s.wsAcceptOptions(r)
	require.NotNil(t, opts)
	assert.False(t, opts.InsecureSkipVerify,
		"InsecureSkipVerify must never be true, even with empty allowlist")
}

// --- C1: login rate limit handler behavior ----------------------------------

// maxAuthFailuresBeforeLock mirrors auth.maxFailuresBeforeLock (which is
// unexported). The two constants must agree; the auth tests exercise the
// authenticator directly, and the assertion here documents the threshold the
// HTTP layer depends on. If auth.maxFailuresBeforeLock changes, update this
// constant to match.
const maxAuthFailuresBeforeLock = 5

// TestLoginRateLimitReturns429 verifies that after maxFailuresBeforeLock
// consecutive wrong-password POSTs from the same IP, the handler returns
// 429 Too Many Requests with a Retry-After header (instead of continuing to
// probe the password).
func TestLoginRateLimitReturns429(t *testing.T) {
	s, _ := newCORSServer(t, nil) // auth password = "admin"

	// Use a fixed-IP remote so the per-IP lockout triggers.
	const clientIP = "203.0.113.7"
	login := func(password string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/auth/login",
			strings.NewReader(`{"password":"`+password+`"}`))
		r.RemoteAddr = clientIP + ":1234"
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}

	// Burn through maxFailuresBeforeLock consecutive wrong passwords.
	for i := 0; i < maxAuthFailuresBeforeLock; i++ {
		w := login("wrong")
		assert.Equal(t, http.StatusUnauthorized, w.Code, "attempt %d", i)
	}
	// The next attempt — even with the CORRECT password — must be 429 because
	// the IP is now locked. The Retry-After header must be present and > 0.
	w := login("admin")
	assert.Equal(t, http.StatusTooManyRequests, w.Code,
		"locked IP must get 429, not 401 (do not probe password while locked)")
	retry := w.Header().Get("Retry-After")
	assert.NotEmpty(t, retry, "Retry-After header must be set on 429")
	n, err := strconv.Atoi(retry)
	require.NoError(t, err)
	assert.Greater(t, n, 0, "Retry-After must be a positive number of seconds")
}

// TestLoginRateLimitDifferentIPsIndependent verifies the lockout is per-IP:
// when one IP is locked, a different IP can still log in normally.
func TestLoginRateLimitDifferentIPsIndependent(t *testing.T) {
	s, _ := newCORSServer(t, nil)
	const lockedIP = "203.0.113.1"
	const otherIP = "198.51.100.2"

	login := func(password, remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/auth/login",
			strings.NewReader(`{"password":"`+password+`"}`))
		r.RemoteAddr = remote + ":5555"
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}

	// Lock the first IP.
	for i := 0; i < maxAuthFailuresBeforeLock; i++ {
		login("wrong", lockedIP)
	}
	wLocked := login("admin", lockedIP)
	assert.Equal(t, http.StatusTooManyRequests, wLocked.Code)

	// A different IP can still log in successfully.
	wOK := login("admin", otherIP)
	assert.Equal(t, http.StatusOK, wOK.Code, "different IP must not be locked")
}

// TestLoginSuccessClearsRateLimit verifies a successful login clears the
// failure counter so a few subsequent mistakes do not immediately re-lock.
func TestLoginSuccessClearsRateLimit(t *testing.T) {
	s, _ := newCORSServer(t, nil)
	const ip = "203.0.113.9"

	login := func(password string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/auth/login",
			strings.NewReader(`{"password":"`+password+`"}`))
		r.RemoteAddr = ip + ":7777"
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}

	// (maxFailuresBeforeLock - 1) failures, then success (clears counter).
	for i := 0; i < maxAuthFailuresBeforeLock-1; i++ {
		login("wrong")
	}
	w := login("admin")
	require.Equal(t, http.StatusOK, w.Code)

	// Another (maxFailuresBeforeLock - 1) failures must NOT lock (counter was
	// reset by the success). The next correct login should still succeed.
	for i := 0; i < maxAuthFailuresBeforeLock-1; i++ {
		login("wrong")
	}
	w = login("admin")
	assert.Equal(t, http.StatusOK, w.Code,
		"counter was reset by success; another near-threshold batch must not lock")
}

// TestLoginSessionCookieSameSiteStrict verifies the session cookie issued on a
// successful login has SameSite=Strict (CSRF defense-in-depth: a third-party
// site cannot ride the user's session even with a credentialed CORS allowlist).
func TestLoginSessionCookieSameSiteStrict(t *testing.T) {
	s, _ := newCORSServer(t, nil)
	r := httptest.NewRequest("POST", "/api/auth/login",
		strings.NewReader(`{"password":"admin","remember":false}`))
	r.RemoteAddr = "192.0.2.1:1"
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code)
	cookies := w.Result().Cookies()
	require.NotEmpty(t, cookies)
	var session *http.Cookie
	for _, c := range cookies {
		if c.Name == "session" {
			session = c
			break
		}
	}
	require.NotNil(t, session, "session cookie must be set on login")
	assert.Equal(t, http.SameSiteStrictMode, session.SameSite,
		"session cookie must be SameSite=Strict (CSRF defense-in-depth)")
	assert.True(t, session.HttpOnly, "session cookie must be HttpOnly")
}
