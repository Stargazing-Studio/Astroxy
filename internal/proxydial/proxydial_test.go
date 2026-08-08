package proxydial

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// TestBuildVMessHeaderStructure verifies the header carries the version,
// command, port, addr type and the body key/IV, and is length-prefixed.
func TestBuildVMessHeaderStructure(t *testing.T) {
	uuid, _ := parseUUID("b8313894-adc8-4f6a-9b8e-7a92c5e3a1f4")
	hdr, bodyKey, bodyIV, err := buildVMessHeader(uuid, "example.com", 443)
	if err != nil {
		t.Fatal(err)
	}
	if len(hdr) < 2 {
		t.Fatal("header too short")
	}
	// First 2 bytes are the big-endian length of (length + body).
	declared := int(hdr[0])<<8 | int(hdr[1])
	if declared != len(hdr) {
		t.Fatalf("declared len %d != actual %d", declared, len(hdr))
	}
	body := hdr[2:]
	// version = 0x01
	if body[0] != 0x01 {
		t.Fatalf("version = %#x, want 0x01", body[0])
	}
	// responseAuth is 16 bytes (skip), then options, security, reserved, command.
	off := 1 + 16
	if body[off] != 0x01 {
		t.Fatalf("options = %#x, want 0x01", body[off])
	}
	if body[off+1] != 0x03 {
		t.Fatalf("security = %#x, want 0x03 (aes-128-cfb)", body[off+1])
	}
	if body[off+3] != 0x01 {
		t.Fatalf("command = %#x, want 0x01 (TCP)", body[off+3])
	}
	// port big-endian 443 = 0x01 0xbb
	portHi, portLo := body[off+4], body[off+5]
	if portHi != 0x01 || portLo != 0xbb {
		t.Fatalf("port = %d %d, want 0x01 0xbb", portHi, portLo)
	}
	// addrType for domain = 0x02
	if body[off+6] != 0x02 {
		t.Fatalf("addrType = %#x, want 0x02 (domain)", body[off+6])
	}
	if body[off+7] != 11 { // len("example.com")
		t.Fatalf("domain len = %d, want 11", body[off+7])
	}
	if string(body[off+8:off+8+11]) != "example.com" {
		t.Fatalf("domain = %q", body[off+8:off+8+11])
	}
	// bodyKey and bodyIV follow (16+16 bytes after the addr + 4 padding at the
	// very end). Body key/IV returned should match the bytes in the header.
	wantKeyOff := off + 8 + 11
	if string(body[wantKeyOff:wantKeyOff+16]) != string(bodyKey) {
		t.Fatalf("bodyKey mismatch")
	}
	if string(body[wantKeyOff+16:wantKeyOff+32]) != string(bodyIV) {
		t.Fatalf("bodyIV mismatch")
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

// TestVMessDialUnsupported verifies ALL vmess Dial calls return ErrUnsupported.
// The in-package legacy client is not reliable against modern AEAD servers, so
// we refuse in-process probe/forward; Clash subscriptions still re-emit vmess.
func TestVMessDialUnsupported(t *testing.T) {
	for _, netw := range []string{"", "tcp", "ws", "grpc", "h2"} {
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
