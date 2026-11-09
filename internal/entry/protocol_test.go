package entry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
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

// TestReadCONNECTRequest verifies parsing of a CONNECT request.
func TestReadCONNECTRequest(t *testing.T) {
	body := "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"
	r := bufio.NewReader(bytes.NewReader([]byte(body)))
	target, _, err := readCONNECTRequest(r)
	require.NoError(t, err)
	assert.Equal(t, "example.com:443", target)
}

// TestReadCONNECTRequestBadMethod verifies non-CONNECT is rejected.
func TestReadCONNECTRequestBadMethod(t *testing.T) {
	r := bufio.NewReader(bytes.NewReader([]byte("GET / HTTP/1.1\r\n\r\n")))
	_, _, err := readCONNECTRequest(r)
	assert.Error(t, err)
}

// TestReadCONNECTRequestMalformed verifies a bad line is rejected.
func TestReadCONNECTRequestMalformed(t *testing.T) {
	r := bufio.NewReader(bytes.NewReader([]byte("garbage")))
	_, _, err := readCONNECTRequest(r)
	assert.Error(t, err)
}

// TestReadCONNECTRequestProxyAuth verifies the Proxy-Authorization header is
// surfaced (case-insensitively) to the caller for constant-time comparison.
func TestReadCONNECTRequestProxyAuth(t *testing.T) {
	body := "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nproxy-authorization: Basic c2VjcmV0\r\n\r\n"
	r := bufio.NewReader(bytes.NewReader([]byte(body)))
	_, auth, err := readCONNECTRequest(r)
	require.NoError(t, err)
	assert.Equal(t, "Basic c2VjcmV0", auth)
}

// TestSocks5HandshakeEndToEnd drives the server handshake against a client
// handshake to verify they interoperate for a domain target.
func TestSocks5HandshakeEndToEnd(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, "")
		errCh <- err
	}()

	require.NoError(t, socks5ClientHandshake(client, "example.com:443", "", ""))
	require.NoError(t, <-errCh)
}

// TestSocks5HandshakeIPv4 verifies an IPv4 target round-trips.
func TestSocks5HandshakeIPv4(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, "")
		errCh <- err
	}()

	require.NoError(t, socks5ClientHandshake(client, "1.2.3.4:80", "", ""))
	require.NoError(t, <-errCh)
}

// TestReadHTTPConnectReply verifies a 200 reply is accepted.
func TestReadHTTPConnectReply(t *testing.T) {
	c, err := readHTTPConnectReply(bytes.NewReader([]byte("HTTP/1.1 200 OK\r\n\r\n")))
	assert.NoError(t, err)
	assert.NotNil(t, c)
}

// TestReadHTTPConnectReplyFailed verifies a non-2xx is rejected.
func TestReadHTTPConnectReplyFailed(t *testing.T) {
	_, err := readHTTPConnectReply(bytes.NewReader([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n")))
	assert.Error(t, err)
}

// TestIsHTTP2xxStrict rejects non-HTTP garbage that the legacy substring
// (" 2") fallback accepted. A real 2xx status line still passes via the
// primary parse path, and a borderline HTTP-shaped line still passes via the
// strict anchored regex fallback; an HTML error page containing " 2" must NOT.
func TestIsHTTP2xxStrict(t *testing.T) {
	// Primary parse path: well-formed status lines with an integer code.
	assert.True(t, isHTTP2xx("HTTP/1.1 200 OK\r\n"))
	assert.True(t, isHTTP2xx("HTTP/1.1 204 No Content\r\n"))
	assert.True(t, isHTTP2xx("HTTP/2 200 \r\n"))
	assert.False(t, isHTTP2xx("HTTP/1.1 502 Bad Gateway\r\n"))
	assert.False(t, isHTTP2xx("HTTP/1.1 301 Moved Permanently\r\n"))

	// Regex fallback path: an HTTP-shaped line whose code field is not a
	// plain integer still passes IF it matches the strict anchored form
	// (HTTP/<ver> <2xx><space>...). The trailing space is required, so a
	// non-status like "HTTP/1.1 200-OK" (no space after the code) is rejected.
	// "HTTP/2 200 " matches the regex with the trailing space.
	assert.True(t, isHTTP2xx("HTTP/2 200 "))

	// Non-HTTP garbage that happens to contain " 2" must now be rejected. Under
	// the old strings.Contains(line, " 2") fallback these were accepted and
	// readHTTPConnectReply would tunnel through a non-tunnel response.
	assert.False(t, isHTTP2xx("<html>error 2</html>"))
	assert.False(t, isHTTP2xx("got 2 bytes back"))
	assert.False(t, isHTTP2xx("not a status line at all"))
	assert.False(t, isHTTP2xx(""))
	assert.False(t, isHTTP2xx("HTTP/1.1 200-OK\r\n"), "no trailing space after code → not a valid status line")
}

// TestReadHTTPConnectReplyRejectsGarbage verifies a non-HTTP response (e.g. an
// HTML error page containing " 2") is rejected instead of tunnelling. This is
// the regression covered by the strict isHTTP2xx fallback.
func TestReadHTTPConnectReplyRejectsGarbage(t *testing.T) {
	_, err := readHTTPConnectReply(bytes.NewReader([]byte("<html>error 2</html>\r\n\r\n")))
	assert.Error(t, err)
}

// captureAuthUpstream is a minimal HTTP CONNECT upstream that records the
// Proxy-Authorization header the client sent, then replies 200 and pipes to a
// dialed target. It is used to verify dialNode sends credentials for both
// user+pass and password-only nodes.
type captureAuthUpstream struct {
	t   *testing.T
	ln  net.Listener
	got string // Proxy-Authorization value seen on the CONNECT request
}

func newCaptureAuthUpstream(t *testing.T) *captureAuthUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	u := &captureAuthUpstream{t: t, ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go u.handle(c)
		}
	}()
	return u
}

func (u *captureAuthUpstream) handle(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	parts := strings.SplitN(strings.TrimRight(line, "\r\n"), " ", 3)
	if len(parts) < 2 {
		return
	}
	target := parts[1]
	for {
		hl, err := br.ReadString('\n')
		if err != nil {
			return
		}
		if hl == "\r\n" || hl == "\n" {
			break
		}
		const prefix = "Proxy-Authorization:"
		if len(hl) >= len(prefix) && strings.EqualFold(hl[:len(prefix)], prefix) {
			u.got = strings.TrimSpace(hl[len(prefix):])
		}
	}
	_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\n\r\n"))
	up, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer up.Close()
	if n := br.Buffered(); n > 0 {
		buf := make([]byte, n)
		_, _ = br.Read(buf)
		_, _ = up.Write(buf)
	}
	pipe(c, up, 5*time.Minute)
}

func (u *captureAuthUpstream) addr() string { return u.ln.Addr().String() }

func (u *captureAuthUpstream) close() { _ = u.ln.Close() }

// dialToAddr is a Dialer that always dials the configured fixed address,
// regardless of the requested address. It lets dialNode dial a test upstream.
type dialToAddr struct{ addr string }

func (d *dialToAddr) DialContext(_ context.Context, _, _ string) (net.Conn, error) {
	return net.Dial("tcp", d.addr)
}

// TestDialNodeHTTPConnectPasswordOnly verifies F1: a password-only HTTP node
// (Username=="", Password!="") sends Proxy-Authorization: Basic with the
// RFC 7235 userinfo ":password" (base64(":pass")), not nothing. The legacy code
// gated on node.Username != "" and sent no auth, failing with a 407.
func TestDialNodeHTTPConnectPasswordOnly(t *testing.T) {
	echo, echoDone := echoTarget(t)
	defer func() { <-echoDone }()
	up := newCaptureAuthUpstream(t)
	defer up.close()

	fw := &tcpForwarder{dialer: &dialToAddr{addr: up.addr()}}
	node := model.Proxy{ID: "n1", Scheme: model.SchemeHTTP, Username: "", Password: "pw-only"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := fw.dialNode(ctx, node, echo)
	require.NoError(t, err)
	defer conn.Close()

	// The upstream should have received a Proxy-Authorization header.
	require.Eventually(t, func() bool { return up.got != "" }, time.Second, 5*time.Millisecond,
		"expected upstream to receive Proxy-Authorization for password-only node")
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(":pw-only"))
	assert.Equal(t, want, up.got, "password-only node must send ':password' userinfo")

	// Echo a byte to confirm the tunnel actually came up (200 + piped).
	_, err = conn.Write([]byte("x"))
	require.NoError(t, err)
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, byte('x'), buf[0])
}

// TestDialNodeHTTPConnectUserPass verifies F1's gate widening does not regress
// the user+password case: a node with both fields set still sends Basic auth
// with "user:pass" userinfo.
func TestDialNodeHTTPConnectUserPass(t *testing.T) {
	echo, echoDone := echoTarget(t)
	defer func() { <-echoDone }()
	up := newCaptureAuthUpstream(t)
	defer up.close()

	fw := &tcpForwarder{dialer: &dialToAddr{addr: up.addr()}}
	node := model.Proxy{ID: "n1", Scheme: model.SchemeHTTP, Username: "alice", Password: "secret"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := fw.dialNode(ctx, node, echo)
	require.NoError(t, err)
	defer conn.Close()

	require.Eventually(t, func() bool { return up.got != "" }, time.Second, 5*time.Millisecond,
		"expected upstream to receive Proxy-Authorization for user+pass node")
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:secret"))
	assert.Equal(t, want, up.got)
}

// TestDialNodeHTTPConnectNoCreds verifies that when neither username nor
// password is set, NO Proxy-Authorization header is sent (the gate widening
// must not accidentally send empty Basic auth).
func TestDialNodeHTTPConnectNoCreds(t *testing.T) {
	echo, echoDone := echoTarget(t)
	defer func() { <-echoDone }()
	up := newCaptureAuthUpstream(t)
	defer up.close()

	fw := &tcpForwarder{dialer: &dialToAddr{addr: up.addr()}}
	node := model.Proxy{ID: "n1", Scheme: model.SchemeHTTP}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := fw.dialNode(ctx, node, echo)
	require.NoError(t, err)
	defer conn.Close()

	// Give the upstream a moment to observe (or not observe) the header. The
	// value must stay empty: no Proxy-Authorization is sent for a no-cred node.
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, up.got, "no Proxy-Authorization should be sent when neither user nor password is set")
}

// authSelectingUpstream is a SOCKS5 upstream that always selects user/pass
// (method 0x02) at greeting and accepts any password (ULen may be 0). It dials
// the real target and pipes both directions. Used to verify the client
// sub-negotiation tolerates a zero-length username.
type authSelectingUpstream struct {
	t       *testing.T
	ln      net.Listener
	gotULen int
	gotUser string
	gotPass string
}

func newAuthSelectingUpstream(t *testing.T) *authSelectingUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	u := &authSelectingUpstream{t: t, ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go u.handle(c)
		}
	}()
	return u
}

func (u *authSelectingUpstream) handle(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	// Greeting.
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return
	}
	if hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	// Always select user/pass (0x02), even if the client only offered no-auth —
	// this models a server that treats the password as a shared token.
	if _, err := c.Write([]byte{0x05, 0x02}); err != nil {
		return
	}
	// Sub-negotiation: ver, ULen, user, PLen, pass.
	var ver [1]byte
	if _, err := io.ReadFull(br, ver[:]); err != nil || ver[0] != 0x01 {
		_, _ = c.Write([]byte{0x01, 0x01})
		return
	}
	var ulen [1]byte
	if _, err := io.ReadFull(br, ulen[:]); err != nil {
		return
	}
	user := make([]byte, ulen[0])
	if _, err := io.ReadFull(br, user); err != nil {
		return
	}
	var plen [1]byte
	if _, err := io.ReadFull(br, plen[:]); err != nil {
		return
	}
	pass := make([]byte, plen[0])
	if _, err := io.ReadFull(br, pass); err != nil {
		return
	}
	u.t.Logf("authSelectingUpstream saw ULen=%d user=%q PLen=%d pass=%q", ulen[0], string(user), plen[0], string(pass))
	u.gotULen = int(ulen[0])
	u.gotUser = string(user)
	u.gotPass = string(pass)
	// Accept.
	if _, err := c.Write([]byte{0x01, 0x00}); err != nil {
		return
	}
	// Request: ver, cmd, rsv, atyp, ...
	var rhdr [4]byte
	if _, err := io.ReadFull(br, rhdr[:]); err != nil {
		return
	}
	if rhdr[0] != 0x05 || rhdr[1] != 0x01 {
		return
	}
	var host string
	switch rhdr[3] {
	case 0x01:
		var ip [4]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	case 0x03:
		var ln [1]byte
		if _, err := io.ReadFull(br, ln[:]); err != nil {
			return
		}
		dom := make([]byte, ln[0])
		if _, err := io.ReadFull(br, dom); err != nil {
			return
		}
		host = string(dom)
	case 0x04:
		var ip [16]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	default:
		return
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(br, portBuf[:]); err != nil {
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(uint16(portBuf[0])<<8|uint16(portBuf[1]))))
	// Success reply.
	if _, err := c.Write(socks5SuccessReply); err != nil {
		return
	}
	up, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer up.Close()
	if n := br.Buffered(); n > 0 {
		buf := make([]byte, n)
		_, _ = br.Read(buf)
		_, _ = up.Write(buf)
	}
	pipe(c, up, 5*time.Minute)
}

func (u *authSelectingUpstream) addr() string { return u.ln.Addr().String() }
func (u *authSelectingUpstream) close()       { _ = u.ln.Close() }

// TestSocks5ClientHandshakePasswordOnly verifies F2: when the server selects
// user/pass (0x02) and the node is password-only (username==""), the client
// sub-negotiation sends ULen=0 and an empty username instead of erroring out.
// RFC 1929 permits a zero-length username; some servers treat the password as
// a shared token and ignore the username field.
func TestSocks5ClientHandshakePasswordOnly(t *testing.T) {
	echo, echoDone := echoTarget(t)
	defer func() { <-echoDone }()
	up := newAuthSelectingUpstream(t)
	defer up.close()

	fw := &tcpForwarder{dialer: &dialToAddr{addr: up.addr()}}
	node := model.Proxy{ID: "n1", Scheme: model.SchemeSocks5, Password: "tok"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := fw.dialNode(ctx, node, echo)
	require.NoError(t, err, "password-only SOCKS5 node must succeed, not error on blank username")
	defer conn.Close()

	// The upstream must have observed ULen=0 and an empty username, with the
	// password carried through as the shared token.
	require.Eventually(t, func() bool { return up.gotPass != "" }, time.Second, 5*time.Millisecond,
		"expected upstream to receive the password sub-negotiation")
	assert.Equal(t, 0, up.gotULen, "ULen must be 0 for a password-only node")
	assert.Equal(t, "", up.gotUser, "username must be empty for a password-only node")
	assert.Equal(t, "tok", up.gotPass, "password must be carried through")

	// Echo a byte to confirm the tunnel came up.
	_, err = conn.Write([]byte("y"))
	require.NoError(t, err)
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, byte('y'), buf[0])
}

// TestSocks5ClientHandshakeUserPass verifies F2's change does not regress the
// user+password case: a node with both fields set still sends the username and
// password through the sub-negotiation when the server selects 0x02.
func TestSocks5ClientHandshakeUserPass(t *testing.T) {
	echo, echoDone := echoTarget(t)
	defer func() { <-echoDone }()
	up := newAuthSelectingUpstream(t)
	defer up.close()

	fw := &tcpForwarder{dialer: &dialToAddr{addr: up.addr()}}
	node := model.Proxy{ID: "n1", Scheme: model.SchemeSocks5, Username: "bob", Password: "pw"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := fw.dialNode(ctx, node, echo)
	require.NoError(t, err)
	defer conn.Close()

	require.Eventually(t, func() bool { return up.gotPass != "" }, time.Second, 5*time.Millisecond)
	assert.Equal(t, 3, up.gotULen)
	assert.Equal(t, "bob", up.gotUser)
	assert.Equal(t, "pw", up.gotPass)
}

// TestDrainConn verifies buffered bytes are read before the underlying conn.
func TestDrainConn(t *testing.T) {
	br := bufio.NewReader(bytes.NewReader([]byte("hello world")))
	c := &drainConn{r: br, Conn: &singleConn{data: []byte("rest")}}
	buf := make([]byte, 5)
	n, err := c.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, 5, n)
	assert.Equal(t, "hello", string(buf))
}

// singleConn is a net.Conn that returns fixed data on Read then EOF.
type singleConn struct {
	data []byte
	off  int
}

func (s *singleConn) Read(p []byte) (int, error) {
	if s.off >= len(s.data) {
		return 0, io.EOF
	}
	n := copy(p, s.data[s.off:])
	s.off += n
	return n, nil
}
func (s *singleConn) Write([]byte) (int, error)        { return 0, io.EOF }
func (s *singleConn) Close() error                     { return nil }
func (s *singleConn) LocalAddr() net.Addr              { return nil }
func (s *singleConn) RemoteAddr() net.Addr             { return nil }
func (s *singleConn) SetDeadline(time.Time) error      { return nil }
func (s *singleConn) SetReadDeadline(time.Time) error  { return nil }
func (s *singleConn) SetWriteDeadline(time.Time) error { return nil }
