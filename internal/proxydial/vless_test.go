package proxydial

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// wantUUID is the 16-byte big-endian layout of
// "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12".
var wantUUID = []byte{
	0xb8, 0x31, 0xf8, 0xa4, 0x3a, 0x28, 0x4e, 0x87,
	0xbf, 0x4d, 0x7a, 0x3f, 0x8c, 0x1e, 0x9d, 0x12,
}

// TestParseVLESSUUID verifies parseVLESSUUID handles the canonical dashed form,
// the undashed form, and rejects malformed input. This is a pure function — no
// network involved.
func TestParseVLESSUUID(t *testing.T) {
	t.Run("canonical_dashed", func(t *testing.T) {
		b, err := parseVLESSUUID("b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(b) != 16 {
			t.Fatalf("got %d bytes, want 16", len(b))
		}
		// Spot-check first and last bytes, then full comparison.
		if b[0] != 0xb8 {
			t.Errorf("byte[0] = %#x, want 0xb8", b[0])
		}
		if b[15] != 0x12 {
			t.Errorf("byte[15] = %#x, want 0x12", b[15])
		}
		for i, want := range wantUUID {
			if b[i] != want {
				t.Errorf("byte[%d] = %#x, want %#x", i, b[i], want)
			}
		}
	})

	t.Run("undashed", func(t *testing.T) {
		b, err := parseVLESSUUID("b831f8a43a284e87bf4d7a3f8c1e9d12")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(b) != 16 {
			t.Fatalf("got %d bytes, want 16", len(b))
		}
		for i, want := range wantUUID {
			if b[i] != want {
				t.Errorf("byte[%d] = %#x, want %#x", i, b[i], want)
			}
		}
	})

	t.Run("invalid", func(t *testing.T) {
		cases := []string{
			"b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d",     // 30 hex chars: too short
			"b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d1200", // 34 hex chars: too long
			"z831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",   // 32 chars but bad hex ('z')
			"",                                       // empty
		}
		for _, c := range cases {
			if _, err := parseVLESSUUID(c); err == nil {
				t.Errorf("input %q: expected error, got nil", c)
			}
		}
	})
}

// TestVLESSHandshakeHeader verifies the full VLESS request header the client
// writes by stubbing the TCP dial with a loopback server (same listener pattern
// as anytls_test.go). TLS is disabled so the VLESS header travels over raw TCP
// and the server reads it directly — no TLS handshake is attempted.
//
// This is also the B1 regression guard: the header must be EXACTLY the spec
// length (version 1 + uuid 16 + addonLen 1 + cmd 1 + atyp 1 + addr+port) with
// NO trailing bytes. The old code appended the port twice (socksAddr already
// encodes port, then Dial appended it again), producing a 36-byte header that a
// real VLESS server would mis-parse. The server now reads exactly 34 bytes and
// then a follow-up Read of 1 byte must return io.EOF — proving no stray port
// bytes remain on the socket.
func TestVLESSHandshakeHeader(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type result struct {
		hdr       []byte
		err       error
		extraRead int
		extraErr  error
	}
	srvCh := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			srvCh <- result{err: err}
			return
		}
		defer c.Close()
		// Spec length for a domain target "example.com":80:
		//   version(1) + uuid(16) + addonLen(1) + cmd(1) + atyp(1) +
		//   len(1) + "example.com"(11) + port(2) = 34 bytes.
		const specLen = 34
		hdr := make([]byte, specLen)
		_, err = io.ReadFull(c, hdr)
		if err != nil {
			srvCh <- result{err: err}
			return
		}
		// B1 regression: after reading exactly specLen bytes, a further Read
		// must NOT return a byte — the client must NOT have appended extra
		// bytes (the old double-port bug wrote 36 bytes, leaving 2 stray
		// bytes). Give the follow-up Read a short deadline so it returns
		// promptly (the client keeps the tunnel open, so without a deadline
		// this Read would block until the test's deferred conn.Close).
		_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		one := make([]byte, 1)
		n, rerr := c.Read(one)
		srvCh <- result{hdr: hdr, err: err, extraRead: n, extraErr: rerr}
	}()

	p := model.Proxy{
		Host:      ln.Addr().(*net.TCPAddr).IP.String(),
		Port:      ln.Addr().(*net.TCPAddr).Port,
		Scheme:    model.SchemeVLESS,
		Password:  "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
		Transport: &model.Transport{TLS: false},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := (&vlessDialer{}).Dial(ctx, p, "example.com:80")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	select {
	case r := <-srvCh:
		if r.err != nil {
			t.Fatalf("server read: %v", r.err)
		}
		hdr := r.hdr
		// B1 regression: header must be exactly 34 bytes, not 36.
		require.Len(t, hdr, 34, "VLESS header must be exactly spec length (no double port)")
		// B1 regression: no stray bytes after the header — the follow-up Read
		// must return 0 bytes and an error (io.EOF once the client closes, or a
		// timeout). The key invariant: it must NOT return 1 byte (which would
		// mean a stray port byte was left on the wire).
		require.Zero(t, r.extraRead, "no stray bytes may follow the header (old double-port bug left 2)")
		require.Error(t, r.extraErr, "follow-up read must error (EOF/timeout), not return data")
		// [0] version
		if hdr[0] != 0x00 {
			t.Errorf("version = %#x, want 0x00", hdr[0])
		}
		// [1..16] uuid
		for i, want := range wantUUID {
			if hdr[1+i] != want {
				t.Errorf("uuid byte[%d] = %#x, want %#x", i, hdr[1+i], want)
			}
		}
		// [17] addon length = 0
		if hdr[17] != 0x00 {
			t.Errorf("addonLen = %#x, want 0x00", hdr[17])
		}
		// [18] command = TCP CONNECT
		if hdr[18] != 0x01 {
			t.Errorf("cmd = %#x, want 0x01", hdr[18])
		}
		// [19] atyp = domain
		if hdr[19] != 0x03 {
			t.Errorf("atyp = %#x, want 0x03 (domain)", hdr[19])
		}
		// [20] domain length
		if hdr[20] != 11 {
			t.Errorf("domain len = %d, want 11", hdr[20])
		}
		// [21..31] domain
		if got := string(hdr[21:32]); got != "example.com" {
			t.Errorf("domain = %q, want %q", got, "example.com")
		}
		// [32..33] port big-endian 80
		if hdr[32] != 0x00 || hdr[33] != 0x50 {
			t.Errorf("port = %02x %02x, want 00 50", hdr[32], hdr[33])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server to read header")
	}
}
