package proxydial

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/proxypool/proxypool/internal/model"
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

func (noopConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (noopConn) Write([]byte) (int, error)        { return 0, nil }
func (noopConn) Close() error                     { return nil }
func (noopConn) LocalAddr() net.Addr             { return nil }
func (noopConn) RemoteAddr() net.Addr            { return nil }
func (noopConn) SetDeadline(t time.Time) error   { return nil }
func (noopConn) SetReadDeadline(t time.Time) error  { return nil }
func (noopConn) SetWriteDeadline(t time.Time) error { return nil }
