package proxydial

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestSocksAddrIPv4 verifies IPv4 address encoding produces atyp 0x01 and the
// 4+2 byte body.
func TestSocksAddrIPv4(t *testing.T) {
	atyp, buf, err := socksAddr("1.2.3.4", "80")
	if err != nil {
		t.Fatal(err)
	}
	if atyp != 0x01 {
		t.Fatalf("atyp = %#x, want 0x01", atyp)
	}
	want := []byte{1, 2, 3, 4, 0, 80}
	if string(buf) != string(want) {
		t.Fatalf("buf = %v, want %v", buf, want)
	}
}

// TestSocksAddrDomain verifies domain encoding uses atyp 0x03 with a length
// prefix.
func TestSocksAddrDomain(t *testing.T) {
	atyp, buf, err := socksAddr("example.com", "443")
	if err != nil {
		t.Fatal(err)
	}
	if atyp != 0x03 {
		t.Fatalf("atyp = %#x, want 0x03", atyp)
	}
	want := []byte{11, 'e', 'x', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'o', 'm', 0x01, 0xbb}
	if string(buf) != string(want) {
		t.Fatalf("buf = %v, want %v", buf, want)
	}
}

// TestSocksAddrIPv6 verifies IPv6 encoding uses atyp 0x04 with 16+2 bytes.
func TestSocksAddrIPv6(t *testing.T) {
	atyp, buf, err := socksAddr("2001:db8::1", "443")
	if err != nil {
		t.Fatal(err)
	}
	if atyp != 0x04 {
		t.Fatalf("atyp = %#x, want 0x04", atyp)
	}
	if len(buf) != 18 {
		t.Fatalf("len(buf) = %d, want 18", len(buf))
	}
}

// TestSocksAddrBadPort rejects invalid ports.
func TestSocksAddrBadPort(t *testing.T) {
	if _, _, err := socksAddr("example.com", "0"); err == nil {
		t.Fatal("expected error for port 0")
	}
	if _, _, err := socksAddr("example.com", "99999"); err == nil {
		t.Fatal("expected error for port > 65535")
	}
	if _, _, err := socksAddr("example.com", "nope"); err == nil {
		t.Fatal("expected error for non-numeric port")
	}
}

// TestParseUUIDRoundTrip verifies UUID parsing accepts dashed and dashless
// forms and rejects bad input.
func TestParseUUIDRoundTrip(t *testing.T) {
	in := "b8313894-adc8-4f6a-9b8e-7a92c5e3a1f4"
	u, err := parseUUID(in)
	if err != nil {
		t.Fatal(err)
	}
	if u[0] != 0xb8 || u[1] != 0x31 || u[15] != 0xf4 {
		t.Fatalf("parsed bytes wrong: %x", u)
	}
	// Dashless form should parse to the same bytes.
	u2, err := parseUUID(strings.ReplaceAll(in, "-", ""))
	if err != nil {
		t.Fatal(err)
	}
	if u != u2 {
		t.Fatalf("dashed and dashless differ: %x vs %x", u, u2)
	}
	if _, err := parseUUID("not-a-uuid"); err == nil {
		t.Fatal("expected error for non-uuid")
	}
}

// TestBuildVMessAEADHeaderBody verifies the AEAD request header body carries
// the version, body key/IV, response auth, options, security, command, port
// and address, and ends with a 4-byte FNV-1a checksum.
func TestBuildVMessAEADHeaderBody(t *testing.T) {
	uuid, _ := parseUUID("b8313894-adc8-4f6a-9b8e-7a92c5e3a1f4")
	_ = uuid
	hdr, bodyKey, bodyIV, responseAuth, err := buildVMessAEADHeaderBody("example.com", 443, byte(securityAES128GCM))
	if err != nil {
		t.Fatal(err)
	}
	// Minimum layout: 1 + 16 + 16 + 1 + 1 + 1 + 1 + 1 + 2 + 1 + 1 + 11 + 0..15 + 4
	if len(hdr) < 1+16+16+4+2+2+11+4 {
		t.Fatalf("header too short: %d", len(hdr))
	}
	// version = 0x01
	if hdr[0] != 0x01 {
		t.Fatalf("version = %#x, want 0x01", hdr[0])
	}
	// requestBodyIV at [1:17], requestBodyKey at [17:33], responseAuth at [33].
	if string(hdr[1:17]) != string(bodyIV[:]) {
		t.Fatalf("requestBodyIV mismatch")
	}
	if string(hdr[17:33]) != string(bodyKey[:]) {
		t.Fatalf("requestBodyKey mismatch")
	}
	if hdr[33] != responseAuth {
		t.Fatalf("responseAuth = %#x, want %#x", hdr[33], responseAuth)
	}
	// options = 0x05 (ChunkStream | GlobalPadding).
	if hdr[34] != 0x05 {
		t.Fatalf("options = %#x, want 0x05", hdr[34])
	}
	// security must be aes-128-gcm (0x03) in the low nibble.
	if hdr[35]&0x0f != 0x03 {
		t.Fatalf("security = %#x, want 0x03 (aes-128-gcm)", hdr[35]&0x0f)
	}
	// reserved = 0x00.
	if hdr[36] != 0x00 {
		t.Fatalf("reserved = %#x, want 0x00", hdr[36])
	}
	// command = 0x01 (TCP).
	if hdr[37] != 0x01 {
		t.Fatalf("command = %#x, want 0x01", hdr[37])
	}
	// port big-endian 443 = 0x01 0xbb.
	portHi, portLo := hdr[38], hdr[39]
	if portHi != 0x01 || portLo != 0xbb {
		t.Fatalf("port = %d %d, want 0x01 0xbb", portHi, portLo)
	}
	// addrType for domain = 0x02.
	if hdr[40] != 0x02 {
		t.Fatalf("addrType = %#x, want 0x02 (domain)", hdr[40])
	}
	if hdr[41] != 11 { // len("example.com")
		t.Fatalf("domain len = %d, want 11", hdr[41])
	}
	if string(hdr[42:42+11]) != "example.com" {
		t.Fatalf("domain = %q", hdr[42:42+11])
	}
	// Last 4 bytes are the FNV-1a checksum of everything before them.
	body := hdr[:len(hdr)-4]
	f := fnv.New32a()
	_, _ = f.Write(body)
	want := f.Sum32()
	got := binary.BigEndian.Uint32(hdr[len(hdr)-4:])
	if want != got {
		t.Fatalf("fnv1a = %#x, want %#x", got, want)
	}

	// Verify the security byte is propagated for every cipher variant.
	for _, tc := range []struct {
		name     string
		security byte
	}{
		{"aes-128-gcm", byte(securityAES128GCM)},
		{"chacha20-poly1305", byte(securityChaCha20Poly1305)},
		{"none", byte(securityNone)},
	} {
		h, _, _, _, err := buildVMessAEADHeaderBody("example.com", 443, tc.security)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := h[35] & 0x0f; got != tc.security {
			t.Fatalf("%s: security = %#x, want %#x", tc.name, got, tc.security)
		}
	}
}

// TestNewDialerSelection verifies the scheme → dialer mapping and that
// unsupported schemes return ErrUnsupported.
func TestNewDialerSelection(t *testing.T) {
	cases := []struct {
		scheme string
		ok     bool
	}{
		{model.SchemeSS, true},
		{model.SchemeVMess, true},
		{model.SchemeTrojan, true},
		{model.SchemeSocks4, true},
		{model.SchemeHysteria2, true},
		{model.SchemeAnyTLS, true},
		{model.SchemeHTTP, false},
		{model.SchemeSocks5, false},
	}
	for _, c := range cases {
		p := model.Proxy{Scheme: c.scheme, Host: "x", Port: 1, Password: "00000000-0000-0000-0000-000000000000"}
		d, err := New(p)
		if c.ok {
			if err != nil {
				t.Errorf("scheme %s: expected dialer, got err %v", c.scheme, err)
			}
			if d == nil {
				t.Errorf("scheme %s: nil dialer", c.scheme)
			}
		} else {
			if !errors.Is(err, ErrUnsupported) {
				t.Errorf("scheme %s: expected ErrUnsupported, got %v", c.scheme, err)
			}
		}
	}
}

// TestVMessDialUnsupported verifies that vmess Dial returns ErrUnsupported for
// transports that require an outer HTTP layer (ws/grpc/h2/http). Raw TCP and
// the empty/default transport are spoken in-process via the AEAD client, so
// they proceed past the transport check and fail at the network layer (host
// "x" doesn't resolve) rather than returning ErrUnsupported.
func TestVMessDialUnsupported(t *testing.T) {
	for _, netw := range []string{"ws", "grpc", "h2", "http"} {
		p := model.Proxy{
			Scheme:    model.SchemeVMess,
			Host:      "x",
			Port:      1,
			Password:  "00000000-0000-0000-0000-000000000000",
			Transport: &model.Transport{Network: netw},
		}
		d, err := New(p)
		if err != nil {
			t.Fatalf("network %q: New: %v", netw, err)
		}
		_, err = d.Dial(context.Background(), p, "example.com:80")
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("network %q: expected ErrUnsupported, got %v", netw, err)
		}
	}
}

// TestSSDialCipherError verifies a bad cipher surfaces a clear error (not a
// panic / false-alive).
func TestSSDialCipherError(t *testing.T) {
	p := model.Proxy{
		Scheme:    model.SchemeSS,
		Host:      "127.0.0.1",
		Port:      1,
		Password:  "secret",
		Transport: &model.Transport{Cipher: "not-a-cipher"},
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Dial(context.Background(), p, "example.com:80")
	if err == nil {
		t.Fatal("expected error for unsupported cipher")
	}
	if !strings.Contains(err.Error(), "ss:") {
		t.Fatalf("error should be ss-prefixed: %v", err)
	}
}

// TestTrojanBadTarget verifies a malformed target is rejected before any dial.
func TestTrojanBadTarget(t *testing.T) {
	p := model.Proxy{Scheme: model.SchemeTrojan, Host: "127.0.0.1", Port: 1, Password: "secret"}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Dial(context.Background(), p, "no-port-host")
	if err == nil {
		t.Fatal("expected error for target without port")
	}
}

// TestVMessAEADLoopback is an end-to-end smoke test of the VMess AEAD client
// against a minimal in-process AEAD server. Because the server side of the
// VMess AEAD protocol is large (authid replay filter, header decryption,
// response header seal, chunk-stream body), and this package only ships a
// client, we run the client against a loopback TCP echo server that speaks
// just enough of the protocol to prove the client's header sealing and body
// encryption are wire-correct:
//
//  1. The server reads the sealed header and fails AEAD-Open on any of the
//     length / payload blocks if the client's KDF, nonce, AAD or salts are
//     wrong. A correct client produces blocks that decrypt cleanly with the
//     server-side KDF (same construction).
//  2. On success the server echoes the decrypted target address back in a
//     minimal AEAD response header (responseAuth + 3 zero bytes), then relays
//     the body chunk-stream: it decrypts each request chunk and re-encrypts
//     the payload into a response chunk. The client writes "ping" and reads
//     "ping" back, proving the body AEADs on both directions agree.
//
// If any AEAD constant, KDF path, nonce layout or AAD value is wrong the
// server's Open() returns an error and the test fails with a clear message.
func TestVMessAEADLoopback(t *testing.T) {
	uuidStr := "b8313894-adc8-4f6a-9b8e-7a92c5e3a1f4"
	uuid, err := parseUUID(uuidStr)
	if err != nil {
		t.Fatal(err)
	}
	cmdKey := vmessCmdKey(uuid)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type result struct {
		err error
	}
	resCh := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			resCh <- result{err: err}
			return
		}
		defer c.Close()
		resCh <- result{err: vmessAEADLoopbackServer(c, cmdKey)}
	}()

	p := model.Proxy{
		Scheme:   model.SchemeVMess,
		Host:     ln.Addr().(*net.TCPAddr).IP.String(),
		Port:     ln.Addr().(*net.TCPAddr).Port,
		Password: uuidStr,
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "example.com:80")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echo = %q, want ping", buf)
	}
	select {
	case r := <-resCh:
		if r.err != nil {
			t.Fatalf("server error: %v", r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server never reported")
	}
}

// noopConn is a minimal net.Conn for plumbing tests if needed later.
type noopConn struct{ net.Conn }

func (noopConn) Read([]byte) (int, error)           { return 0, io.EOF }
func (noopConn) Write([]byte) (int, error)          { return 0, nil }
func (noopConn) Close() error                       { return nil }
func (noopConn) LocalAddr() net.Addr                { return nil }
func (noopConn) RemoteAddr() net.Addr               { return nil }
func (noopConn) SetDeadline(t time.Time) error      { return nil }
func (noopConn) SetReadDeadline(t time.Time) error  { return nil }
func (noopConn) SetWriteDeadline(t time.Time) error { return nil }

// TestSocks4HandshakeIPv4 verifies the SOCKS4 client emits the correct wire
// bytes for an IPv4 CONNECT and the tunnel carries data after a 0x5a grant.
func TestSocks4HandshakeIPv4(t *testing.T) {
	// Minimal SOCKS4 server: read the request, assert it, reply 0x5a, echo.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type result struct {
		req []byte
		err error
	}
	resCh := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			resCh <- result{err: err}
			return
		}
		defer c.Close()
		// SOCKS4 request: VN CD DSTPORT(2) DSTIP(4) USERID\0 = 9 bytes minimum.
		hdr := make([]byte, 9)
		if _, err := io.ReadFull(c, hdr); err != nil {
			resCh <- result{err: err}
			return
		}
		if hdr[0] != 0x04 || hdr[1] != 0x01 {
			resCh <- result{err: fmt.Errorf("bad VN/CD: %x %x", hdr[0], hdr[1])}
			return
		}
		port := uint16(hdr[2])<<8 | uint16(hdr[3])
		if port != 80 {
			resCh <- result{err: fmt.Errorf("bad port %d", port)}
			return
		}
		// DSTIP should be 1.2.3.4.
		if !bytes.Equal(hdr[4:8], []byte{1, 2, 3, 4}) {
			resCh <- result{err: fmt.Errorf("bad dstip %v", hdr[4:8])}
			return
		}
		if hdr[8] != 0x00 {
			resCh <- result{err: fmt.Errorf("expected null userid terminator, got %x", hdr[8])}
			return
		}
		// Reply: VN=0 CD=0x5a + 6 zero bytes.
		if _, err := c.Write([]byte{0x00, 0x5a, 0, 0, 0, 0, 0, 0}); err != nil {
			resCh <- result{err: err}
			return
		}
		// Report the parsed request now, then keep the tunnel alive by echoing
		// until the client disconnects. The result is sent before the echo so
		// the test can proceed; closing happens when io.Copy returns.
		resCh <- result{req: hdr}
		_, _ = io.Copy(c, c)
	}()

	p := model.Proxy{Scheme: model.SchemeSocks4, Host: ln.Addr().(*net.TCPAddr).IP.String(), Port: ln.Addr().(*net.TCPAddr).Port}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "1.2.3.4:80")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	// Write through the tunnel and read the echo to prove it's a real tunnel.
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf) != "hello" {
		t.Fatalf("echo = %q, want hello", buf)
	}
	// Verify the server-side assertion passed.
	select {
	case r := <-resCh:
		if r.err != nil {
			t.Fatalf("server saw bad request: %v", r.err)
		}
	case <-time.After(time.Second):
		t.Fatal("server never reported")
	}
}

// TestSocks4HandshakeDomain verifies SOCKS4a encoding for a hostname target:
// the client sends the invalid 0.0.0.1 IP plus the hostname, and the server
// grants the connect.
func TestSocks4HandshakeDomain(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type result struct {
		host string
		err  error
	}
	resCh := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			resCh <- result{err: err}
			return
		}
		defer c.Close()
		// VN CD DSTPORT(2) DSTIP(4) USERID\0 = 9 bytes.
		hdr := make([]byte, 9)
		if _, err := io.ReadFull(c, hdr); err != nil {
			resCh <- result{err: err}
			return
		}
		if hdr[0] != 0x04 || hdr[1] != 0x01 {
			resCh <- result{err: fmt.Errorf("bad VN/CD")}
			return
		}
		// SOCKS4a sentinel: 0.0.0.x with x != 0.
		if !(hdr[4] == 0 && hdr[5] == 0 && hdr[6] == 0 && hdr[7] != 0) {
			resCh <- result{err: fmt.Errorf("expected 4a sentinel, got %v", hdr[4:8])}
			return
		}
		// Read the hostname until null terminator.
		var host []byte
		one := make([]byte, 1)
		for {
			if _, err := io.ReadFull(c, one); err != nil {
				resCh <- result{err: err}
				return
			}
			if one[0] == 0 {
				break
			}
			host = append(host, one[0])
		}
		if _, err := c.Write([]byte{0x00, 0x5a, 0, 0, 0, 0, 0, 0}); err != nil {
			resCh <- result{err: err}
			return
		}
		resCh <- result{host: string(host)}
	}()

	p := model.Proxy{Scheme: model.SchemeSocks4, Host: ln.Addr().(*net.TCPAddr).IP.String(), Port: ln.Addr().(*net.TCPAddr).Port}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "example.com:443")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	select {
	case r := <-resCh:
		if r.err != nil {
			t.Fatalf("server saw bad request: %v", r.err)
		}
		if r.host != "example.com" {
			t.Fatalf("server read host %q, want example.com", r.host)
		}
	case <-time.After(time.Second):
		t.Fatal("server never reported")
	}
}

// TestSocks4Rejected verifies a non-0x5a reply is surfaced as an error (so the
// node is marked dead rather than falsely alive).
func TestSocks4Rejected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		// Drain the 9-byte request, then reject (0x5b = rejected).
		hdr := make([]byte, 9)
		_, _ = io.ReadFull(c, hdr)
		_, _ = c.Write([]byte{0x00, 0x5b, 0, 0, 0, 0, 0, 0})
	}()

	p := model.Proxy{Scheme: model.SchemeSocks4, Host: ln.Addr().(*net.TCPAddr).IP.String(), Port: ln.Addr().(*net.TCPAddr).Port}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = d.Dial(ctx, p, "1.2.3.4:80")
	if err == nil {
		t.Fatal("expected error for rejected connect")
	}
	if !strings.Contains(err.Error(), "socks4") {
		t.Fatalf("error should be socks4-prefixed: %v", err)
	}
}
