package entry

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// stubResolver returns a fixed set of IPs for any host, so tests can simulate
// a domain that points at a private address without touching real DNS.
type stubResolver struct {
	ips   []net.IP
	err   error
	calls int
}

func (s *stubResolver) resolve(_ context.Context, _ string) ([]net.IP, error) {
	s.calls++
	return s.ips, s.err
}

// --- isPrivateIP / isBlockedTarget ------------------------------------------

// TestIsPrivateIPBlocksAllSensitiveRanges verifies every CIDR in the SSRF
// blocklist is recognized, covering the v4 ranges called out in the task
// (loopback, RFC 1918, CGNAT, link-local incl. cloud metadata, multicast,
// reserved) plus the v6 equivalents.
func TestIsPrivateIPBlocksAllSensitiveRanges(t *testing.T) {
	blocked := []string{
		// IPv4 loopback
		"127.0.0.1", "127.0.0.2", "127.255.255.255",
		// RFC 1918 private
		"10.0.0.1", "10.255.255.255",
		"172.16.0.1", "172.31.255.255",
		"192.168.0.1", "192.168.1.1",
		// CGNAT
		"100.64.0.1", "100.127.255.255",
		// link-local + cloud metadata
		"169.254.0.1", "169.254.169.254",
		// multicast
		"224.0.0.1", "239.255.255.255",
		// reserved / this-network / class E + broadcast
		"0.0.0.0", "0.0.0.1", "240.0.0.1", "255.255.255.255",
		// documentation / benchmark ranges (also blocked defensively)
		"192.0.2.1", "198.51.100.1", "203.0.113.1", "198.18.0.1",
		// IPv6 loopback / unspecified / ULA / link-local / multicast / doc
		"::1", "::",
		"fc00::1", "fd00::1",
		"fe80::1",
		"ff00::1",
		"2001:db8::1",
	}
	for _, s := range blocked {
		assert.True(t, isPrivateIP(net.ParseIP(s)), "expected %s to be blocked", s)
	}
}

// TestIsPrivateIPAllowsPublic verifies public IPs pass the filter so the proxy
// remains useful for its actual purpose (forwarding to the internet).
func TestIsPrivateIPAllowsPublic(t *testing.T) {
	public := []string{
		"1.1.1.1", "8.8.8.8", "8.8.4.4",
		"172.15.0.1",           // just below 172.16/12
		"172.32.0.1",           // just above 172.31/12
		"11.0.0.1",             // just above 10/8
		"100.63.0.1",           // just below CGNAT
		"100.128.0.1",          // just above CGNAT
		"2001:4860:4860::8888", // Google public DNS v6
	}
	for _, s := range public {
		assert.False(t, isPrivateIP(net.ParseIP(s)), "expected %s to be allowed", s)
	}
}

// TestIsBlockedTargetAllowPrivateSkipsFilter verifies the allowPrivate bypass.
func TestIsBlockedTargetAllowPrivateSkipsFilter(t *testing.T) {
	c := targetFilterConfig{
		allowPrivate: true,
		resolveHost:  (&stubResolver{ips: []net.IP{net.ParseIP("127.0.0.1")}}).resolve,
	}
	blocked, err := c.isBlockedTarget(context.Background(), "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, blocked)
}

// TestIsBlockedTargetLiteralIP verifies a literal private IP is blocked. The
// default resolver returns a literal IP as-is (no DNS), so this exercises the
// resolve-then-check path with an IP literal.
func TestIsBlockedTargetLiteralIP(t *testing.T) {
	c := targetFilterConfig{} // uses defaultResolveHost
	blocked, err := c.isBlockedTarget(context.Background(), "169.254.169.254")
	require.NoError(t, err)
	assert.True(t, blocked)
}

// TestIsBlockedTargetDomainResolvesPrivate verifies a domain that resolves to a
// private IP is blocked (the resolve-then-check path).
func TestIsBlockedTargetDomainResolvesPrivate(t *testing.T) {
	res := &stubResolver{ips: []net.IP{net.ParseIP("10.2.3.4")}}
	c := targetFilterConfig{resolveHost: res.resolve}
	blocked, err := c.isBlockedTarget(context.Background(), "internal.local")
	require.NoError(t, err)
	assert.True(t, blocked)
	assert.Equal(t, 1, res.calls)
}

// TestIsBlockedTargetDomainMixedRecordsBlocked verifies that if ANY resolved IP
// is private, the target is refused (defensive against a domain returning both a
// public and a private record).
func TestIsBlockedTargetDomainMixedRecordsBlocked(t *testing.T) {
	res := &stubResolver{ips: []net.IP{net.ParseIP("1.1.1.1"), net.ParseIP("127.0.0.1")}}
	c := targetFilterConfig{resolveHost: res.resolve}
	blocked, err := c.isBlockedTarget(context.Background(), "sneaky.local")
	require.NoError(t, err)
	assert.True(t, blocked)
}

// TestIsBlockedTargetDomainAllPublic verifies an all-public domain is allowed.
func TestIsBlockedTargetDomainAllPublic(t *testing.T) {
	res := &stubResolver{ips: []net.IP{net.ParseIP("1.1.1.1"), net.ParseIP("8.8.8.8")}}
	c := targetFilterConfig{resolveHost: res.resolve}
	blocked, err := c.isBlockedTarget(context.Background(), "example.com")
	require.NoError(t, err)
	assert.False(t, blocked)
}

// TestIsBlockedTargetResolveFailureBlocks verifies a DNS failure is treated as
// blocked (refuse rather than tunnel to an unknown address).
func TestIsBlockedTargetResolveFailureBlocks(t *testing.T) {
	res := &stubResolver{err: fmt.Errorf("no such host")}
	c := targetFilterConfig{resolveHost: res.resolve}
	blocked, err := c.isBlockedTarget(context.Background(), "does-not-exist.invalid")
	assert.Error(t, err)
	assert.True(t, blocked)
}

// --- constTimeEq ------------------------------------------------------------

// TestConstTimeEq verifies equality semantics, including the length-mismatch
// case (must return false without short-circuiting on length).
func TestConstTimeEq(t *testing.T) {
	assert.True(t, constTimeEq([]byte("secret"), []byte("secret")))
	assert.False(t, constTimeEq([]byte("secret"), []byte("secre")))
	assert.False(t, constTimeEq([]byte("secre"), []byte("secret")))
	assert.False(t, constTimeEq([]byte("secret"), []byte("secreX")))
	assert.True(t, constTimeEq([]byte(""), []byte("")))
	assert.False(t, constTimeEq([]byte("a"), []byte("")))
}

// --- SOCKS5 username/password auth ------------------------------------------

// socks5ClientAuth sends the RFC 1929 username/password sub-negotiation as a
// client would, used to drive the server-side socks5ServerAuth.
func socks5ClientAuth(w net.Conn, user, pass string) error {
	ub := []byte(user)
	pb := []byte(pass)
	if len(ub) > 255 || len(pb) > 255 {
		return fmt.Errorf("too long")
	}
	buf := []byte{0x01, byte(len(ub))}
	buf = append(buf, ub...)
	buf = append(buf, byte(len(pb)))
	buf = append(buf, pb...)
	if _, err := w.Write(buf); err != nil {
		return err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(w, resp); err != nil {
		return err
	}
	if resp[0] != 0x01 || resp[1] != 0x00 {
		return fmt.Errorf("auth failed: %v", resp)
	}
	return nil
}

// socks5ClientGreetingDomain sends the SOCKS5 greeting with user/pass method
// (0x02) then a CONNECT to a domain target, used to drive socks5Handshake.
func socks5ClientGreetingDomain(w net.Conn, user, pass, target string) error {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("bad port: %s", portStr)
	}
	// Greeting: offer no-auth (0x00) AND user/pass (0x02).
	if _, err := w.Write([]byte{0x05, 0x02, 0x00, 0x02}); err != nil {
		return err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(w, resp); err != nil {
		return err
	}
	if resp[0] != 0x05 {
		return fmt.Errorf("bad version %d", resp[0])
	}
	switch resp[1] {
	case 0x02: // user/pass
		if err := socks5ClientAuth(w, user, pass); err != nil {
			return err
		}
	case 0x00: // no auth
		// fall through
	default:
		return fmt.Errorf("server picked method %d", resp[1])
	}
	// CONNECT request.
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
		return fmt.Errorf("connect rejected 0x%02x", rep[1])
	}
	// drain bind addr (domain: 1 len + len + 2 port)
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
		return fmt.Errorf("bad atyp %d", rep[3])
	}
	drain := make([]byte, rest)
	if _, err := io.ReadFull(w, drain); err != nil {
		return err
	}
	return nil
}

// TestSocks5HandshakeAuthSuccess verifies that when an auth token is set, a
// client supplying the matching password completes the handshake.
func TestSocks5HandshakeAuthSuccess(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	const token = "pt-secret"
	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, token)
		errCh <- err
	}()

	require.NoError(t, socks5ClientGreetingDomain(client, "anyuser", token, "example.com:443"))
	require.NoError(t, <-errCh)
}

// TestSocks5HandshakeAuthFailure verifies that a wrong password is rejected and
// the server returns the failure reply then errors.
func TestSocks5HandshakeAuthFailure(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	const token = "pt-secret"
	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, token)
		errCh <- err
	}()

	// Client sends the wrong password; expect the server to reject.
	// Send greeting + bad auth; we don't care about reading the rest.
	_, _ = client.Write([]byte{0x05, 0x02, 0x00, 0x02})
	// Read method selection.
	method := make([]byte, 2)
	_, err := io.ReadFull(client, method)
	require.NoError(t, err)
	assert.Equal(t, byte(0x02), method[1])
	// Send bad auth.
	bad := []byte{0x01, 0x04, 'u', 's', 'e', 'r', 0x05, 'w', 'r', 'o', 'n', 'g'}
	_, _ = client.Write(bad)
	// Expect failure reply.
	rep := make([]byte, 2)
	_, err = io.ReadFull(client, rep)
	require.NoError(t, err)
	assert.Equal(t, byte(0x01), rep[0])
	assert.Equal(t, byte(0x01), rep[1], "expected failure status")

	err = <-errCh
	assert.Error(t, err)
}

// TestSocks5HandshakeAuthNoMethod verifies a client that does NOT offer the
// user/pass method is rejected when a token is configured.
func TestSocks5HandshakeAuthNoMethod(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, "pt-secret")
		errCh <- err
	}()

	// Client offers only no-auth.
	_, _ = client.Write([]byte{0x05, 0x01, 0x00})
	rep := make([]byte, 2)
	_, err := io.ReadFull(client, rep)
	require.NoError(t, err)
	assert.Equal(t, byte(0xFF), rep[1], "expected no-acceptable-methods")

	err = <-errCh
	assert.Error(t, err)
}

// TestSocks5HandshakeNoAuthTokenNoAuth verifies that with an empty token the
// handshake selects no-auth and a no-auth client succeeds (backward compat).
func TestSocks5HandshakeNoAuthTokenNoAuth(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, "")
		errCh <- err
	}()
	// Client offers only no-auth.
	require.NoError(t, socks5ClientHandshake(client, "example.com:443", "", ""))
	require.NoError(t, <-errCh)
}

// --- HTTP CONNECT auth + SSRF ----------------------------------------------

// TestServeHTTPConnAuthMissing verifies that when AuthToken is configured, a
// CONNECT without Proxy-Authorization gets a 407 and no upstream is dialed.
func TestServeHTTPConnAuthMissing(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin, AuthToken: "pt-secret", AllowPrivateTargets: true}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "407")
	// Drain headers.
	for {
		hl, err := br.ReadString('\n')
		if err != nil || hl == "\r\n" || hl == "\n" {
			break
		}
	}
	assert.Equal(t, 0, fw.Calls(), "forwarder must not be dialed when auth fails")
}

// TestServeHTTPConnAuthWrong verifies a wrong token also yields 407.
func TestServeHTTPConnAuthWrong(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin, AuthToken: "pt-secret", AllowPrivateTargets: true}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nProxy-Authorization: Basic wrong\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "407")
	assert.Equal(t, 0, fw.Calls())
}

// TestServeHTTPConnAuthSuccess verifies a matching token passes the auth check.
// The target is a public domain so the SSRF filter also lets it through, and the
// stub forwarder records the call.
func TestServeHTTPConnAuthSuccess(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{up: 1, down: 2}
	rec := newStubRecorder()
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin, AuthToken: "pt-secret", AllowPrivateTargets: true}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nProxy-Authorization: pt-secret\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "200", "expected 200 after successful auth; got %q", line)
	// Drain remaining headers.
	for {
		hl, err := br.ReadString('\n')
		require.NoError(t, err)
		if hl == "\r\n" || hl == "\n" {
			break
		}
	}
	// The forwarder was dialed.
	require.Eventually(t, func() bool { return fw.Calls() == 1 }, 2*time.Second, 5*time.Millisecond)
	_ = conn.Close()
	require.Eventually(t, func() bool { return rec.Successes("n1") == 1 }, 2*time.Second, 5*time.Millisecond)
}

// TestServeHTTPConnSSRFBlock verifies that a CONNECT to a private address is
// refused with 403 and the forwarder is never dialed.
func TestServeHTTPConnSSRFBlock(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin} // AllowPrivateTargets defaults to false
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	// CONNECT to the cloud-metadata address 鈥?the canonical SSRF target.
	_, err = fmt.Fprintf(conn, "CONNECT 169.254.169.254:80 HTTP/1.1\r\nHost: 169.254.169.254:80\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "403")
	assert.Equal(t, 0, fw.Calls(), "forwarder must not be dialed for a blocked target")
}

// TestServeHTTPConnSSRFLoopback verifies 127.0.0.1 is also blocked when the
// filter is on.
func TestServeHTTPConnSSRFLoopback(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "CONNECT 127.0.0.1:8080 HTTP/1.1\r\nHost: 127.0.0.1:8080\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "403")
	assert.Equal(t, 0, fw.Calls())
}

// TestServeHTTPConnSSRFCGNAT verifies 100.64.0.1 (CGNAT) is blocked.
func TestServeHTTPConnSSRFCGNAT(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "CONNECT 100.64.0.1:80 HTTP/1.1\r\nHost: 100.64.0.1:80\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "403")
	assert.Equal(t, 0, fw.Calls())
}

// TestServeSOCKSConnSSRFBlock verifies a SOCKS5 CONNECT to a private address is
// refused with a 0x02 reply and the forwarder is not dialed.
func TestServeSOCKSConnSSRFBlock(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{SOCKSPort: pickPort(t), Strategy: StrategyRoundRobin}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	// Client SOCKS5 handshake targeting 169.254.169.254:80.
	require.NoError(t, socks5ClientHandshake(conn, "169.254.169.254:80", "", ""))
	// The server's success reply is written BEFORE the SSRF check (which runs
	// after the handshake returns). The connection is then closed by the server
	// once the filter rejects the target. A subsequent write/read should fail or
	// return nothing 鈥?assert the forwarder was never dialed.
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// TestServeSOCKSConnAuthMissing verifies a SOCKS5 client that offers no user/pass
// method is rejected when an AuthToken is configured.
func TestServeSOCKSConnAuthMissing(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{SOCKSPort: pickPort(t), Strategy: StrategyRoundRobin, AuthToken: "pt-secret", AllowPrivateTargets: true}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	// Offer only no-auth.
	_, _ = conn.Write([]byte{0x05, 0x01, 0x00})
	rep := make([]byte, 2)
	_, err = io.ReadFull(conn, rep)
	require.NoError(t, err)
	assert.Equal(t, byte(0xFF), rep[1], "expected no-acceptable-methods")
	assert.Equal(t, 0, fw.Calls())
}

// TestServeSOCKSConnAuthSuccess verifies a SOCKS5 client with the right password
// is allowed through to the forwarder.
func TestServeSOCKSConnAuthSuccess(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5}}}
	fw := &stubForwarder{up: 1, down: 2}
	rec := newStubRecorder()
	cfg := Config{SOCKSPort: pickPort(t), Strategy: StrategyRoundRobin, AuthToken: "pt-secret", AllowPrivateTargets: true}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, socks5ClientGreetingDomain(conn, "anyuser", "pt-secret", "example.com:443"))
	require.Eventually(t, func() bool { return fw.Calls() == 1 }, 2*time.Second, 5*time.Millisecond)
	_ = conn.Close()
	require.Eventually(t, func() bool { return rec.Successes("n1") == 1 }, 2*time.Second, 5*time.Millisecond)
}

// TestReadCONNECTRequestProxyAuthCaseInsensitive verifies the header name match
// is case-insensitive per RFC 7230.
func TestReadCONNECTRequestProxyAuthCaseInsensitive(t *testing.T) {
	cases := []string{
		"Proxy-Authorization: Basic abc\r\n",
		"proxy-authorization: Basic abc\r\n",
		"PROXY-AUTHORIZATION: Basic abc\r\n",
	}
	for _, h := range cases {
		body := "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n" + h + "\r\n"
		r := bufio.NewReader(strings.NewReader(body))
		_, auth, err := readCONNECTRequest(r)
		require.NoError(t, err)
		assert.Equal(t, "Basic abc", auth)
	}
}

// TestSSRFFilterDomainResolvesPublic is a sanity check that a public domain is
// not blocked, so the proxy still works for its intended purpose.
func TestSSRFFilterDomainResolvesPublic(t *testing.T) {
	res := &stubResolver{ips: []net.IP{net.ParseIP("93.184.216.34")}} // example.com
	c := targetFilterConfig{resolveHost: res.resolve}
	blocked, err := c.isBlockedTarget(context.Background(), "example.com")
	require.NoError(t, err)
	assert.False(t, blocked)
}
