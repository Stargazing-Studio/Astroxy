// This file implements the server-side entry-listener protocol parsing:
// reading HTTP CONNECT requests, the SOCKS5 server handshake (with optional
// RFC 1929 username/password sub-negotiation, constant-time password compare,
// and a per-client key hook), and the default tcpForwarder that dials the
// upstream node and bridges the client to it (including client-side SOCKS5
// and HTTP CONNECT handshakes when the upstream itself is a SOCKS5/HTTP proxy).
package entry

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

// --- HTTP CONNECT ----------------------------------------------------------

// readCONNECTRequest parses a "CONNECT host:port HTTP/1.1" request from the
// client, consumes the trailing CRLF, and returns the target host:port along
// with the value of the Proxy-Authorization header (empty if absent). Only
// CONNECT is supported; other methods yield an error.
//
// The Proxy-Authorization header is surfaced (rather than consumed silently)
// so the caller can apply constant-time token comparison after the request line
// is parsed. Keeping the read + auth extraction together avoids a second pass
// over the headers.
func readCONNECTRequest(r *bufio.Reader) (target, proxyAuth string, err error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", "", err
	}
	line = strings.TrimRight(line, "\r\n")
	parts := strings.SplitN(line, " ", 3)
	if len(parts) < 3 {
		return "", "", fmt.Errorf("malformed request: %q", line)
	}
	method, target := parts[0], parts[1]
	if !strings.EqualFold(method, "CONNECT") {
		return "", "", fmt.Errorf("unsupported method %q", method)
	}
	// Consume headers up to the blank line, capturing Proxy-Authorization.
	for {
		hl, err := r.ReadString('\n')
		if err != nil {
			return "", "", err
		}
		if hl == "\r\n" || hl == "\n" {
			break
		}
		if proxyAuth == "" {
			// Case-insensitive header match per RFC 7230. Only the first
			// occurrence is kept; duplicate headers are ignored.
			const prefix = "Proxy-Authorization:"
			if len(hl) >= len(prefix) && strings.EqualFold(hl[:len(prefix)], prefix) {
				proxyAuth = strings.TrimSpace(hl[len(prefix):])
			}
		}
	}
	return target, proxyAuth, nil
}

// --- SOCKS5 handshake ------------------------------------------------------

// socks5Handshake performs a SOCKS5 server handshake and returns the requested
// target host:port. When authToken is non-empty it advertises username/password
// authentication (method 0x02) and rejects the connection if the client does
// not offer it or supplies the wrong password; when authToken is empty it falls
// back to no-auth (0x00) to preserve the original open-proxy behaviour (a
// caller that left auth_token unset is warned at Start time).
//
// It writes the success reply before returning so tests driving the server side
// against a client handshake (which reads the success frame) see the same wire
// shape. The production SOCKS5 entry path (serveSOCKSConn) calls
// socks5HandshakeWithAuth directly so it can defer writing the success reply
// until after the SSRF + routing + pool-preflight checks, keeping an
// exhaustion 0x01 reply from racing the success frame on the wire.
func socks5Handshake(client net.Conn, authToken string) (string, error) {
	target, successReply, _, err := socks5HandshakeWithAuth(client, authToken, nil)
	if err != nil {
		return "", err
	}
	if _, err := client.Write(successReply); err != nil {
		return "", err
	}
	return target, nil
}

// socks5SuccessReply is the SOCKS5 CONNECT-success reply (REP=0x00, bind
// 0.0.0.0:0). It is returned (not written) by socks5HandshakeWithAuth so the
// caller decides WHEN to acknowledge the tunnel — after the SSRF / routing /
// pool-preflight checks pass. Writing it eagerly would let an exhaustion or
// ruleset refusal race the success frame on the wire.
var socks5SuccessReply = []byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}

// socks5HandshakeWithAuth is the full-form handshake that accepts a custom
// password-check function. The function returns (matchedName, ok); when ok is
// false the handshake fails the client. When the function is nil, the default
// constTimeEq against authToken is used.
//
// It returns the resolved target and the success reply bytes WITHOUT writing
// the success reply, so the caller can run the SSRF / routing / pool-preflight
// checks first and then write either the success reply (tunnel up) or the
// appropriate failure reply (0x02 ruleset / 0x01 exhaustion). A failure leaves
// the connection in a state the caller should close.
func socks5HandshakeWithAuth(client net.Conn, authToken string, authPassword func(password string) (string, bool)) (target string, successReply []byte, account string, err error) {
	br := bufio.NewReader(client)
	// Greeting: version, nmethods, methods.
	var ver [1]byte
	if _, err := io.ReadFull(br, ver[:]); err != nil {
		return "", nil, "", err
	}
	if ver[0] != 0x05 {
		return "", nil, "", errors.New("socks: not v5")
	}
	var nmethods [1]byte
	if _, err := io.ReadFull(br, nmethods[:]); err != nil {
		return "", nil, "", err
	}
	methods := make([]byte, nmethods[0])
	if _, err := io.ReadFull(br, methods); err != nil {
		return "", nil, "", err
	}
	// Negotiate auth. When a token is configured we require user/pass (0x02);
	// otherwise we select no-auth (0x00). If the client offers neither the
	// required method nor no-auth, we reply 0xFF (no acceptable methods).
	if authToken != "" {
		if !byteIn(methods, 0x02) {
			_, _ = client.Write([]byte{0x05, 0xFF}) // no acceptable methods
			return "", nil, "", errors.New("socks: client refused username/password auth")
		}
		if _, err := client.Write([]byte{0x05, 0x02}); err != nil { // select user/pass
			return "", nil, "", err
		}
		name, authErr := socks5ServerAuth(br, client, authToken, authPassword)
		if authErr != nil {
			return "", nil, "", authErr
		}
		account = name
	} else {
		if !byteIn(methods, 0x00) {
			_, _ = client.Write([]byte{0x05, 0xFF})
			return "", nil, "", errors.New("socks: client offered no acceptable auth")
		}
		if _, err := client.Write([]byte{0x05, 0x00}); err != nil {
			return "", nil, "", err
		}
	}

	// Request: ver, cmd, rsv, atyp, addr, port.
	var hdr [4]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return "", nil, "", err
	}
	if hdr[0] != 0x05 {
		return "", nil, "", errors.New("socks: bad request version")
	}
	if hdr[1] != 0x01 { // only CONNECT
		_ = writeSocksReply(client, 0x07) // command not supported
		return "", nil, "", errors.New("socks: only CONNECT supported")
	}
	var host string
	switch hdr[3] {
	case 0x01: // IPv4
		var ip [4]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return "", nil, "", err
		}
		host = net.IP(ip[:]).String()
	case 0x03: // domain
		var ln [1]byte
		if _, err := io.ReadFull(br, ln[:]); err != nil {
			return "", nil, "", err
		}
		dom := make([]byte, ln[0])
		if _, err := io.ReadFull(br, dom); err != nil {
			return "", nil, "", err
		}
		host = string(dom)
	case 0x04: // IPv6
		var ip [16]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return "", nil, "", err
		}
		host = net.IP(ip[:]).String()
	default:
		_ = writeSocksReply(client, 0x08) // address type not supported
		return "", nil, "", errors.New("socks: bad address type")
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(br, portBuf[:]); err != nil {
		return "", nil, "", err
	}
	port := binary.BigEndian.Uint16(portBuf[:])
	target = net.JoinHostPort(host, strconv.Itoa(int(port)))

	// Return the success reply for the caller to write AFTER its SSRF / routing /
	// pool-preflight checks pass (see socks5SuccessReply). Returning it instead
	// of writing it eagerly is what keeps a refusal reply from racing the success
	// frame on the wire.
	return target, socks5SuccessReply, account, nil
}

// socks5ServerAuth performs the RFC 1929 username/password sub-negotiation on
// the server side. The password is compared against authToken in constant time
// (when authPassword is nil) or delegated to authPassword (when non-nil, so
// the service can check per-client keys). On mismatch it replies 0x01 (failure)
// and returns an error so the caller closes the connection; the client MUST
// close on 0x01 per the RFC.
func socks5ServerAuth(br *bufio.Reader, client net.Conn, authToken string, authPassword func(password string) (string, bool)) (account string, err error) {
	// Sub-negotiation version (0x01), username length, username, password
	// length, password.
	var ver [1]byte
	if _, err := io.ReadFull(br, ver[:]); err != nil {
		return "", err
	}
	if ver[0] != 0x01 {
		return "", errors.New("socks: bad auth subnegotiation version")
	}
	var ulen [1]byte
	if _, err := io.ReadFull(br, ulen[:]); err != nil {
		return "", err
	}
	user := make([]byte, ulen[0])
	if _, err := io.ReadFull(br, user); err != nil {
		return "", err
	}
	var plen [1]byte
	if _, err := io.ReadFull(br, plen[:]); err != nil {
		return "", err
	}
	pass := make([]byte, plen[0])
	if _, err := io.ReadFull(br, pass); err != nil {
		return "", err
	}
	// The username is not used for auth (single shared token); it is still
	// consumed so the request framing stays aligned. Only the password must
	// match. When a custom authPassword hook is provided (per-client keys),
	// delegate to it; otherwise constant-time compare against authToken.
	if authPassword != nil {
		name, ok := authPassword(string(pass))
		if !ok {
			_, _ = client.Write([]byte{0x01, 0x01}) // v1, failure
			return "", errors.New("socks: auth failed")
		}
		account = name
	} else if !constTimeEq([]byte(authToken), pass) {
		_, _ = client.Write([]byte{0x01, 0x01}) // v1, failure
		return "", errors.New("socks: auth failed")
	}
	if _, err := client.Write([]byte{0x01, 0x00}); err != nil { // v1, success
		return "", err
	}
	return account, nil
}

// constTimeEq reports whether a and b are byte-equal in constant time. It does
// not short-circuit on length mismatch: the loop runs over the longer slice
// (xor'd against a synthetic zero tail) so the timing is independent of the
// secret's length up to the longer of the two inputs.
func constTimeEq(a, b []byte) bool {
	n := len(a)
	if m := len(b); m > n {
		n = m
	}
	var diff byte
	for i := 0; i < n; i++ {
		var x, y byte
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		diff |= x ^ y
	}
	return diff == 0
}

// byteIn reports whether v is present in set. Used for SOCKS5 method selection.
func byteIn(set []byte, v byte) bool {
	for _, m := range set {
		if m == v {
			return true
		}
	}
	return false
}

// writeSocksReply writes a SOCKS5 reply with the given code.
func writeSocksReply(client net.Conn, code byte) error {
	_, err := client.Write([]byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// http2xxRe is the strict fallback for isHTTP2xx: an anchored HTTP status line
// carrying a 2xx code, e.g. "HTTP/1.1 200 OK" or "HTTP/2 204". The primary
// parse path in isHTTP2xx splits on spaces and strconv.Atoi-parses field 2; this
// regex only runs when that parse fails (a borderline-but-valid reply that
// Fields did not split cleanly). It rejects non-HTTP garbage that happens to
// contain " 2" — which the legacy strings.Contains fallback accepted, leaking
// bytes by tunnelling through a non-tunnel response.
var http2xxRe = regexp.MustCompile(`^HTTP/\d(?:\.\d)? 2\d\d `)

// isHTTP2xx reports whether line is an HTTP status line carrying a 2xx status
// code. It splits the status line on spaces and parses field 2 ("HTTP/1.1 200
// OK" → "200"); a code in [200,300) is accepted. When the line is not shaped
// like an HTTP status line or the code field is not an integer, it falls back
// to a strict anchored regex (^HTTP/\d(?:\.\d)? 2\d\d ) instead of a loose
// substring (" 2") check, so a non-HTTP line containing " 2" (e.g. an HTML
// error page) no longer tunnels — strict parsing is an improvement, not a
// regression.
func isHTTP2xx(line string) bool {
	fields := strings.Fields(line)
	if len(fields) >= 2 {
		if code, err := strconv.Atoi(fields[1]); err == nil {
			return code >= 200 && code < 300
		}
	}
	return http2xxRe.MatchString(line)
}

// --- bufConn / drainConn ---------------------------------------------------

// drainConn reads from the bufio.Reader (which wraps the same underlying conn
// and may have buffered bytes beyond the handshake) and writes/closes to the
// original Conn. Embedding net.Conn preserves Write/Close/Deadline for the
// forwarder.
type drainConn struct {
	r *bufio.Reader
	net.Conn
}

// Read drains the bufio.Reader first so bytes buffered during the handshake
// are not lost when the forwarder starts bridging.
func (d *drainConn) Read(p []byte) (int, error) {
	return d.r.Read(p)
}

// --- default forwarder -----------------------------------------------------

// tcpForwarder is the default Forwarder. It dials the upstream node and
// bridges the client to it, forwarding the original target. For
// HTTP/HTTPS/SOCKS5 nodes it performs the appropriate upstream handshake so
// the target is reached through the node; for ss/vmess/trojan/socks4/hy2/anytls
// it uses proxydial for a real protocol handshake. The returned counters are
// bytes flowing from / to the client.
type tcpForwarder struct {
	dialer Dialer
}

// Forward dials the upstream node, prepares it to reach target, and bridges
// client <-> node until either side closes. It returns the bytes uploaded
// (read from the client) and downloaded (read from the node). An error from
// dialNode or from pipe is surfaced; a pipe error does NOT roll back bytes
// already exchanged.
func (f *tcpForwarder) Forward(ctx context.Context, client net.Conn, node model.Proxy, target string) (uint64, uint64, error) {
	upstream, err := f.dialNode(ctx, node, target)
	if err != nil {
		return 0, 0, err
	}
	defer upstream.Close()
	return pipe(client, upstream, forwardIdleTimeout(ctx))
}

// forwardIdleTimeout extracts the idle timeout threaded through the context by
// the entry Service. The Service stashes it before calling Forward so the
// default forwarder can apply the same idle deadline the direct path uses,
// without the forwarder holding a back-reference to the Service. Defaults to
// 5m when unset (matching defaultIdleTimeout).
func forwardIdleTimeout(ctx context.Context) time.Duration {
	if v, ok := ctx.Value(idleTimeoutKey{}).(time.Duration); ok && v > 0 {
		return v
	}
	return 5 * time.Minute
}

// forwardHandshakeTimeout extracts the handshake timeout threaded through the
// context by the entry Service. Defaults to 30s when unset.
func forwardHandshakeTimeout(ctx context.Context) time.Duration {
	if v, ok := ctx.Value(handshakeTimeoutKey{}).(time.Duration); ok && v > 0 {
		return v
	}
	return 30 * time.Second
}

// idleTimeoutKey is the context key for the pipe idle timeout.
type idleTimeoutKey struct{}

// handshakeTimeoutKey is the context key for the upstream handshake timeout.
type handshakeTimeoutKey struct{}

// dialNode dials the upstream proxy and prepares it to reach target. For
// ss/vmess/trojan/socks4/hysteria2/anytls it uses the shared proxydial package
// for a real protocol handshake addressed to target. For HTTP/HTTPS it issues a
// CONNECT through the node; for SOCKS5 it performs a client-side SOCKS5
// handshake. The returned net.Conn is already handshaked and addressed to
// target so the caller can pipe bytes directly.
func (f *tcpForwarder) dialNode(ctx context.Context, node model.Proxy, target string) (net.Conn, error) {
	switch node.Scheme {
	case model.SchemeSS, model.SchemeVMess, model.SchemeTrojan, model.SchemeSocks4, model.SchemeHysteria2, model.SchemeAnyTLS:
		d, err := proxydial.New(node)
		if err != nil {
			// Unsupported transport (e.g. vmess grpc/h2): refuse rather than
			// raw-TCP fallback — piping client bytes to a protocol-speaking
			// node without a handshake just hangs the client. SOCKS4 is routed
			// here because net/http can't speak socks4://, so the entry layer
			// must perform the real SOCKS4/4a handshake via proxydial.
			return nil, fmt.Errorf("entry: cannot forward via %s: %w", node.Scheme, err)
		}
		return d.Dial(ctx, node, target)
	}

	addr := net.JoinHostPort(node.Host, strconv.Itoa(node.Port))
	upstream, err := f.dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	// Cap the upstream handshake reads so a black-hole upstream (accepts the
	// TCP dial but never speaks the proxy protocol) fails fast instead of
	// hanging until the dialer's context deadline. Cleared on success so the
	// pipe idle deadline takes over for the bulk transfer.
	hsto := forwardHandshakeTimeout(ctx)
	_ = upstream.SetReadDeadline(time.Now().Add(hsto))
	defer func() { _ = upstream.SetReadDeadline(time.Time{}) }()
	switch node.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS:
		// Issue CONNECT through the HTTP proxy. When the node carries
		// credentials, send Proxy-Authorization (RFC 7235) so authenticating
		// upstreams accept the tunnel instead of replying 407. A password-only
		// node (valid RFC 7235 userinfo ":password") is covered too: the gate is
		// on either field being set, and the creds construction below already
		// yields ":password" when username is empty.
		req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
		if node.Username != "" || node.Password != "" {
			creds := node.Username + ":" + node.Password
			req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(creds)) + "\r\n"
		}
		req += "\r\n"
		if _, err := upstream.Write([]byte(req)); err != nil {
			_ = upstream.Close()
			return nil, err
		}
		if err := readHTTPConnectReply(upstream); err != nil {
			_ = upstream.Close()
			return nil, err
		}
	case model.SchemeSocks5:
		if err := socks5ClientHandshake(upstream, target, node.Username, node.Password); err != nil {
			_ = upstream.Close()
			return nil, err
		}
	}
	return upstream, nil
}

// readHTTPConnectReply reads the CONNECT response status line + headers and
// accepts any 2xx (200–299). The status code is parsed from field 2 of the
// status line (e.g. "HTTP/1.1 200 OK"); a parse failure falls back to the
// legacy substring check so a malformed-but-successful reply still tunnels.
func readHTTPConnectReply(r io.Reader) error {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	if err != nil {
		return err
	}
	if !isHTTP2xx(line) {
		return fmt.Errorf("connect failed: %s", strings.TrimSpace(line))
	}
	for {
		hl, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		if hl == "\r\n" || hl == "\n" {
			return nil
		}
	}
}

// socks5ClientHandshake performs the client side of a SOCKS5 CONNECT to target
// (host:port) over the upstream connection. When username OR password is
// non-empty it offers no-auth + RFC 1929 user/pass methods and performs the
// sub-negotiation when the server selects user/pass; otherwise it uses the
// no-auth-only path. A password-only node (username == "") is accepted in the
// sub-negotiation: RFC 1929 permits a zero-length username (ULen=0), and some
// SOCKS5 servers treat the password as a shared token and ignore the username
// field, so ULen=0 is emitted and no username bytes are appended.
func socks5ClientHandshake(upstream net.Conn, target, username, password string) error {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("bad port: %s", portStr)
	}
	// Greeting: offer no-auth, plus user/pass (0x02) when credentials are set.
	// A password configured with no username (a SOCKS5-only proxy that treats
	// the password as the shared token) still needs the method offered; the
	// server-side handshake ignores the username field, so offering 0x02 with a
	// blank username is valid.
	if username != "" || password != "" {
		if _, err := upstream.Write([]byte{0x05, 0x02, 0x00, 0x02}); err != nil {
			return err
		}
	} else {
		if _, err := upstream.Write([]byte{0x05, 0x01, 0x00}); err != nil {
			return err
		}
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(upstream, resp); err != nil {
		return err
	}
	if resp[0] != 0x05 {
		return errors.New("socks5: bad version")
	}
	switch resp[1] {
	case 0x00:
		// no-auth selected (server may pick this even when we offered 0x02)
	case 0x02:
		// RFC 1929 username/password sub-negotiation. A password-only node
		// (username == "") is valid: the greeting above offered 0x02 whenever
		// either field was set, and RFC 1929 permits a zero-length username
		// (ULen=0). Some SOCKS5 servers treat the password as a shared token
		// and ignore the username field, so we do NOT bail on an empty
		// username here — byte(len(username)) emits 0 and the append below
		// appends nothing, producing the correct ULen=0 framing.
		if len(username) > 255 || len(password) > 255 {
			return errors.New("socks5: credential too long")
		}
		sub := []byte{0x01, byte(len(username))}
		sub = append(sub, username...)
		sub = append(sub, byte(len(password)))
		sub = append(sub, password...)
		if _, err := upstream.Write(sub); err != nil {
			return err
		}
		ack := make([]byte, 2)
		if _, err := io.ReadFull(upstream, ack); err != nil {
			return err
		}
		if ack[0] != 0x01 || ack[1] != 0x00 {
			return errors.New("socks5: auth rejected")
		}
	default:
		return fmt.Errorf("socks5: greeting rejected 0x%02x", resp[1])
	}
	// Request.
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 0x01)
			req = append(req, v4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("socks5: host too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	portBytes := []byte{byte(port >> 8), byte(port & 0xff)}
	req = append(req, portBytes...)
	if _, err := upstream.Write(req); err != nil {
		return err
	}
	rep := make([]byte, 4)
	if _, err := io.ReadFull(upstream, rep); err != nil {
		return err
	}
	if rep[1] != 0x00 {
		return fmt.Errorf("socks5: connect rejected 0x%02x", rep[1])
	}
	// Drain the bind address based on the address type.
	var rest int
	switch rep[3] {
	case 0x01:
		rest = 4 + 2
	case 0x04:
		rest = 16 + 2
	case 0x03:
		ln := make([]byte, 1)
		if _, err := io.ReadFull(upstream, ln); err != nil {
			return err
		}
		rest = int(ln[0]) + 2
	default:
		return errors.New("socks5: bad bind atyp")
	}
	buf := make([]byte, rest)
	if _, err := io.ReadFull(upstream, buf); err != nil {
		return err
	}
	return nil
}
