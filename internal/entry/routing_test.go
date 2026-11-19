package entry

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// --- direct / reject routing over HTTP CONNECT -------------------------------

// stubDirectDialer records the dial address and returns a pipe pair so the
// bridge completes without opening a real socket.
type stubDirectDialer struct {
	mu    sync.Mutex
	addr  string
	calls int
}

func (d *stubDirectDialer) DialContext(_ context.Context, _ string, address string) (net.Conn, error) {
	d.mu.Lock()
	d.calls++
	d.addr = address
	d.mu.Unlock()
	a, b := net.Pipe()
	go func() {
		// Keep the pipe open briefly so the bridge doesn't immediately EOF.
		time.Sleep(50 * time.Millisecond)
		_ = b.Close()
	}()
	return a, nil
}

func (d *stubDirectDialer) Calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *stubDirectDialer) Address() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addr
}

// TestServeHTTPConnRuleReject verifies a reject rule yields 403 and the
// forwarder is never dialed.
func TestServeHTTPConnRuleReject(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{
		HTTPPort:            pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		Rules: []RuleConfig{
			{Match: "banned.example", Action: RuleActionReject},
		},
	}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = writeCONNECT(conn, "banned.example:443")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "403")
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// TestServeHTTPConnRuleDirect verifies a direct rule bypasses the pool and dials
// the target locally (via the injected DirectDialer).
func TestServeHTTPConnRuleDirect(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	dd := &stubDirectDialer{}
	cfg := Config{
		HTTPPort:            pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		Rules: []RuleConfig{
			{Match: "direct.example", Action: RuleActionDirect},
		},
	}
	svc := New(cfg, src,
		WithForwarder(fw),
		WithRecorder(rec),
		WithBlacklister(&stubBlacklister{}),
		WithDirectDialer(dd),
	)
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = writeCONNECT(conn, "direct.example:443")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "200", "direct rule should acknowledge the tunnel")
	// The direct dialer was called with the target.
	require.Eventually(t, func() bool { return dd.Calls() == 1 }, 1*time.Second, 5*time.Millisecond)
	assert.Equal(t, "direct.example:443", dd.Address())
	// The pool forwarder was NOT dialed.
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// TestServeHTTPConnRuleProxyDefault verifies a host that matches no rule falls
// through to the pool (default proxy action).
func TestServeHTTPConnRuleProxyDefault(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{up: 1, down: 1}
	rec := newStubRecorder()
	cfg := Config{
		HTTPPort:            pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		Rules: []RuleConfig{
			{Match: "other.example", Action: RuleActionReject},
		},
	}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = writeCONNECT(conn, "passthrough.example:443")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "200", "default proxy rule should acknowledge")
	require.Eventually(t, func() bool { return fw.Calls() == 1 }, 1*time.Second, 5*time.Millisecond)
}

// TestServeHTTPConnRuleDirectSSRFBlock verifies that even a direct rule is
// gated by the SSRF filter: a direct rule matching a domain that resolves to a
// private IP is refused. (We simulate this with an IP-literal target, which the
// SSRF filter checks directly without DNS.)
func TestServeHTTPConnRuleDirectSSRFBlock(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	dd := &stubDirectDialer{}
	cfg := Config{
		HTTPPort: pickPort(t),
		Strategy: StrategyRoundRobin,
		// AllowPrivateTargets=false (default) so SSRF filter is on.
		Rules: []RuleConfig{
			{Match: "127.0.0.1", Action: RuleActionDirect},
		},
	}
	svc := New(cfg, src,
		WithForwarder(fw),
		WithRecorder(rec),
		WithBlacklister(&stubBlacklister{}),
		WithDirectDialer(dd),
	)
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	// Note: 127.0.0.1 is an IP literal — it never matches a domain rule, so the
	// rule doesn't fire and the SSRF filter blocks the private target. This
	// verifies the "IP literals skip rules + SSRF still applies" path.
	_, err = writeCONNECT(conn, "127.0.0.1:8080")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "403")
	require.Eventually(t, func() bool { return dd.Calls() == 0 && fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// --- direct / reject routing over SOCKS5 -------------------------------------

// TestServeSOCKSConnRuleReject verifies a reject rule yields a 0x02 SOCKS5
// reply (connection not allowed by ruleset) and the forwarder is not dialed.
func TestServeSOCKSConnRuleReject(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{
		SOCKSPort:           pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		Rules: []RuleConfig{
			{Match: "banned.example", Action: RuleActionReject},
		},
	}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	// SOCKS5 no-auth handshake + CONNECT to banned.example:443. The reject rule
	// fires BEFORE the success reply is written, so the client sees a 0x02
	// (connection not allowed) reply instead of a success frame followed by a
	// silent drop.
	require.Error(t, socks5ClientHandshakeDomainOnly(conn, "banned.example", 443))
	// The forwarder must never be dialed.
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// TestServeSOCKSConnRuleDirect verifies a direct rule over SOCKS5 dials the
// target locally (via the injected DirectDialer) and does not touch the pool.
func TestServeSOCKSConnRuleDirect(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	dd := &stubDirectDialer{}
	cfg := Config{
		SOCKSPort:           pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		Rules: []RuleConfig{
			{Match: "direct.example", Action: RuleActionDirect},
		},
	}
	svc := New(cfg, src,
		WithForwarder(fw),
		WithRecorder(rec),
		WithBlacklister(&stubBlacklister{}),
		WithDirectDialer(dd),
	)
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, socks5ClientHandshakeDomainOnly(conn, "direct.example", 443))
	require.Eventually(t, func() bool { return dd.Calls() == 1 }, 1*time.Second, 5*time.Millisecond)
	assert.Equal(t, "direct.example:443", dd.Address())
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// --- SOCKS5 multi-key auth ---------------------------------------------------

// TestServeSOCKSConnAPIKeyAuth verifies a SOCKS5 client presenting a per-client
// key passes authentication when APIKeys is configured (the multi-key path via
// the checkAuth callback).
func TestServeSOCKSConnAPIKeyAuth(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5}}}
	fw := &stubForwarder{up: 1, down: 1}
	rec := newStubRecorder()
	cfg := Config{
		SOCKSPort:           pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		APIKeys: []APIKey{
			{Name: "phone", Key: "k-phone"},
			{Name: "laptop", Key: "k-laptop"},
		},
	}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	// SOCKS5 greeting + user/pass auth with the "phone" key, then CONNECT.
	require.NoError(t, socks5ClientGreetingDomain(conn, "anyuser", "k-phone", "example.com:443"))
	require.Eventually(t, func() bool { return fw.Calls() == 1 }, 2*time.Second, 5*time.Millisecond)
}

// TestServeSOCKSConnAPIKeyAuthWrongKey verifies a wrong per-client key is
// rejected over SOCKS5 (the checkAuth callback returns false).
func TestServeSOCKSConnAPIKeyAuthWrongKey(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{
		SOCKSPort:           pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		APIKeys: []APIKey{
			{Name: "phone", Key: "k-phone"},
		},
	}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	// Send greeting offering user/pass + no-auth.
	_, _ = conn.Write([]byte{0x05, 0x02, 0x00, 0x02})
	method := make([]byte, 2)
	_, err = io.ReadFull(conn, method)
	require.NoError(t, err)
	assert.Equal(t, byte(0x02), method[1], "server should select user/pass")
	// Send bad key. The server replies 0x01,0x01 (failure) then closes the
	// connection; reading the reply should succeed, and a follow-up read
	// returns EOF (which we tolerate — the close is the expected behaviour).
	// Password is "wrongk" (6 bytes); the length prefix MUST match.
	bad := []byte{0x01, 0x04, 'u', 's', 'e', 'r', 0x06, 'w', 'r', 'o', 'n', 'g', 'k'}
	_, _ = conn.Write(bad)
	rep := make([]byte, 2)
	_, err = io.ReadFull(conn, rep)
	require.NoError(t, err)
	assert.Equal(t, byte(0x01), rep[1], "expected auth failure reply")
	// The server closes after a 0x01 reply; a subsequent read yields EOF. Set a
	// read deadline so the test can't hang if the server ever stops closing.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, err = conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, io.EOF, "server should close after auth failure")
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// --- HTTP CONNECT multi-key auth --------------------------------------------

// TestServeHTTPConnAPIKeyAuth verifies an HTTP CONNECT client presenting a
// per-client key passes authentication when APIKeys is configured.
func TestServeHTTPConnAPIKeyAuth(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{up: 1, down: 1}
	rec := newStubRecorder()
	cfg := Config{
		HTTPPort:            pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		APIKeys: []APIKey{
			{Name: "phone", Key: "k-phone"},
		},
	}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = writeCONNECTWithAuth(conn, "example.com:443", "k-phone")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "200", "per-client key should authenticate")
	require.Eventually(t, func() bool { return fw.Calls() == 1 }, 2*time.Second, 5*time.Millisecond)
}

// TestServeHTTPConnAPIKeyAuthWrong verifies a wrong per-client key yields 407.
func TestServeHTTPConnAPIKeyAuthWrong(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{
		HTTPPort:            pickPort(t),
		Strategy:            StrategyRoundRobin,
		AllowPrivateTargets: true,
		APIKeys: []APIKey{
			{Name: "phone", Key: "k-phone"},
		},
	}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = writeCONNECTWithAuth(conn, "example.com:443", "wrong-key")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "407")
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// --- helpers -----------------------------------------------------------------

// writeCONNECT writes a bare CONNECT request (no Proxy-Authorization).
func writeCONNECT(conn net.Conn, target string) (int, error) {
	req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"
	return conn.Write([]byte(req))
}

// writeCONNECTWithAuth writes a CONNECT request with a Proxy-Authorization
// header carrying the given token.
func writeCONNECTWithAuth(conn net.Conn, target, token string) (int, error) {
	req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\nProxy-Authorization: " + token + "\r\n\r\n"
	return conn.Write([]byte(req))
}

// socks5ClientHandshakeDomainOnly performs a SOCKS5 no-auth CONNECT to a domain
// target (no user/password sub-negotiation). Used for rule tests where no auth
// is configured.
func socks5ClientHandshakeDomainOnly(w net.Conn, host string, port int) error {
	// Greeting: no-auth only.
	if _, err := w.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(w, resp); err != nil {
		return err
	}
	if resp[0] != 0x05 || resp[1] != 0x00 {
		return errors.New("socks5: greeting rejected")
	}
	// CONNECT request with domain address type.
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, host...)
	req = append(req, byte(port>>8), byte(port&0xff))
	if _, err := w.Write(req); err != nil {
		return err
	}
	rep := make([]byte, 4)
	if _, err := io.ReadFull(w, rep); err != nil {
		return err
	}
	if rep[1] != 0x00 {
		return errors.New("socks5: connect rejected 0x" + strconv.Itoa(int(rep[1])))
	}
	// Drain bind address.
	var rest int
	switch rep[3] {
	case 0x01:
		rest = 4 + 2
	case 0x04:
		rest = 16 + 2
	case 0x03:
		ln := make([]byte, 1)
		if _, err := io.ReadFull(w, ln); err != nil {
			return err
		}
		rest = int(ln[0]) + 2
	default:
		return errors.New("socks5: bad bind atyp")
	}
	drain := make([]byte, rest)
	if _, err := io.ReadFull(w, drain); err != nil {
		return err
	}
	return nil
}
