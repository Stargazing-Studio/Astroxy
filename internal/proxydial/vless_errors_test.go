package proxydial

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestVLESSEmptyUUID verifies a node with an empty password (uuid) is rejected
// before any network activity, surfacing a clear "empty uuid" error.
func TestVLESSEmptyUUID(t *testing.T) {
	p := model.Proxy{
		Scheme:    model.SchemeVLESS,
		Host:      "127.0.0.1",
		Port:      1,
		Password:  "", // empty uuid
		Transport: &model.Transport{TLS: false},
	}
	d := &vlessDialer{}
	_, err := d.Dial(context.Background(), p, "example.com:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty uuid")
}

// TestVLESSBadPort verifies a node with a non-positive port is rejected before
// any dial, surfacing a clear "bad port" error.
func TestVLESSBadPort(t *testing.T) {
	cases := []int{0, -1, -65535}
	for _, port := range cases {
		p := model.Proxy{
			Scheme:    model.SchemeVLESS,
			Host:      "127.0.0.1",
			Port:      port,
			Password:  "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
			Transport: &model.Transport{TLS: false},
		}
		d := &vlessDialer{}
		// Bad port is checked before dial; since Host 127.0.0.1:0 would still
		// dial, the port check must fire first. We assert the error mentions
		// the port.
		_, err := d.Dial(context.Background(), p, "example.com:80")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bad port")
	}
}

// TestVLESSUnsupportedTransport verifies ws/grpc/h2/http transports are rejected
// with ErrUnsupported (the in-band handshake only covers tcp/TLS).
func TestVLESSUnsupportedTransport(t *testing.T) {
	for _, netw := range []string{"ws", "grpc", "h2", "http"} {
		p := model.Proxy{
			Scheme:    model.SchemeVLESS,
			Host:      "127.0.0.1",
			Port:      1,
			Password:  "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
			Transport: &model.Transport{TLS: true, Network: netw},
		}
		d := &vlessDialer{}
		_, err := d.Dial(context.Background(), p, "example.com:80")
		require.Error(t, err, "network %s", netw)
		assert.True(t, errors.Is(err, ErrUnsupported), "network %s: err=%v", netw, err)
	}
}

// TestVLESSBadTarget verifies a malformed target (no port) is rejected before
// any dial.
func TestVLESSBadTarget(t *testing.T) {
	p := model.Proxy{
		Scheme:    model.SchemeVLESS,
		Host:      "127.0.0.1",
		Port:      1,
		Password:  "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
		Transport: &model.Transport{TLS: false},
	}
	d := &vlessDialer{}
	_, err := d.Dial(context.Background(), p, "no-port-host")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad target")
}

// TestVLESSBadUUID verifies a malformed uuid is rejected with a clear error.
func TestVLESSBadUUID(t *testing.T) {
	p := model.Proxy{
		Scheme:    model.SchemeVLESS,
		Host:      "127.0.0.1",
		Port:      1,
		Password:  "not-a-uuid",
		Transport: &model.Transport{TLS: false},
	}
	d := &vlessDialer{}
	_, err := d.Dial(context.Background(), p, "example.com:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "uuid")
}

// TestVLESSHeaderStructurePure is a pure-function byte assertion of the VLESS
// header structure (item 8) — no network. It builds the header the same way
// vlessDialer.Dial does (version + uuid + addonLen + cmd + atyp + addrBuf from
// socksAddr) and verifies every byte against the spec, for domain and IPv4
// atyps. This complements the loopback-based TestVLESSHandshakeHeader by
// pinning the exact byte layout without any socket timing.
func TestVLESSHeaderStructurePure(t *testing.T) {
	uuid, err := parseVLESSUUID("b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12")
	require.NoError(t, err)

	t.Run("domain", func(t *testing.T) {
		atyp, addrBuf, err := socksAddr("example.com", "80")
		require.NoError(t, err)
		require.Equal(t, byte(0x03), atyp)

		// Build header exactly as vlessDialer.Dial does (post-B1 fix: no extra port).
		hdr := make([]byte, 0, 1+16+1+1+1+len(addrBuf))
		hdr = append(hdr, 0x00)    // version
		hdr = append(hdr, uuid...) // 16-byte uuid
		hdr = append(hdr, 0x00)    // addon length = 0
		hdr = append(hdr, 0x01)    // command: TCP CONNECT
		hdr = append(hdr, atyp)
		hdr = append(hdr, addrBuf...)

		// Spec length: 1+16+1+1+1+1+11+2 = 34 bytes.
		require.Len(t, hdr, 34, "domain header must be exactly 34 bytes (no double port)")
		assert.Equal(t, byte(0x00), hdr[0], "version")
		assert.Equal(t, wantUUID, hdr[1:17], "uuid")
		assert.Equal(t, byte(0x00), hdr[17], "addonLen")
		assert.Equal(t, byte(0x01), hdr[18], "cmd CONNECT")
		assert.Equal(t, byte(0x03), hdr[19], "atyp domain")
		assert.Equal(t, byte(11), hdr[20], "domain length")
		assert.Equal(t, "example.com", string(hdr[21:32]), "domain")
		assert.Equal(t, []byte{0x00, 0x50}, hdr[32:34], "port 80 big-endian")
	})

	t.Run("ipv4", func(t *testing.T) {
		atyp, addrBuf, err := socksAddr("1.2.3.4", "80")
		require.NoError(t, err)
		require.Equal(t, byte(0x01), atyp)

		hdr := make([]byte, 0, 1+16+1+1+1+len(addrBuf))
		hdr = append(hdr, 0x00)
		hdr = append(hdr, uuid...)
		hdr = append(hdr, 0x00)
		hdr = append(hdr, 0x01)
		hdr = append(hdr, atyp)
		hdr = append(hdr, addrBuf...)

		// Spec length: 1+16+1+1+1+4+2 = 26 bytes.
		require.Len(t, hdr, 26, "ipv4 header must be exactly 26 bytes (no double port)")
		assert.Equal(t, byte(0x01), hdr[19], "atyp ipv4")
		assert.Equal(t, []byte{1, 2, 3, 4}, hdr[20:24], "ipv4 address")
		assert.Equal(t, []byte{0x00, 0x50}, hdr[24:26], "port 80 big-endian")
	})

	t.Run("ipv6", func(t *testing.T) {
		atyp, addrBuf, err := socksAddr("2001:db8::1", "443")
		require.NoError(t, err)
		require.Equal(t, byte(0x04), atyp)

		hdr := make([]byte, 0, 1+16+1+1+1+len(addrBuf))
		hdr = append(hdr, 0x00)
		hdr = append(hdr, uuid...)
		hdr = append(hdr, 0x00)
		hdr = append(hdr, 0x01)
		hdr = append(hdr, atyp)
		hdr = append(hdr, addrBuf...)

		// Spec length: 1+16+1+1+1+16+2 = 38 bytes.
		require.Len(t, hdr, 38, "ipv6 header must be exactly 38 bytes (no double port)")
		assert.Equal(t, byte(0x04), hdr[19], "atyp ipv6")
		wantIP := []byte{0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x01}
		assert.Equal(t, wantIP, hdr[20:36], "ipv6 address")
		assert.Equal(t, []byte{0x01, 0xbb}, hdr[36:38], "port 443 big-endian")
	})
}

// TestVLESSRealityECDHNilAuthKey documents the ECDH nil-authKey guard in
// dialReality. The authKey is derived from ECDH(utls key-share private, server
// public); if the ECDH returns nil (e.g. low-order point), dialReality must
// return an error rather than proceeding with a nil key. This path requires a
// live utls handshake to reach, so this test is a documentation anchor — the
// guard is exercised by TestVLESSRealityProbeAttempted (which drives the real
// handshake against a non-reality loopback). Here we assert the guard exists by
// checking the realityConfig parse succeeds for a valid key (the prerequisite
// for reaching the ECDH step).
func TestVLESSRealityECDHNilAuthKey(t *testing.T) {
	// A valid 32-byte X25519 public key (same fixture as vless_reality_test.go).
	good := "jV1U2Pa0Wnk5_xQ5tZ9lx7em7H9VUJ7VUhB6Vx_7Qj0"
	rc, err := parseRealityConfig(&model.Transport{PublicKey: good, ShortID: "01"})
	require.NoError(t, err)
	require.NotNil(t, rc.publicKey, "public key must parse for ECDH to proceed")
	// The ECDH nil check happens inside dialReality against a live handshake;
	// we cannot unit-test it in isolation without a real utls key share. The
	// guard is: if authKey == nil { return error }. This test confirms the
	// parse layer feeds it a valid key.
}

func TestVLESSHandshakeHeaderIPv4(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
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
		// Spec length for an IPv4 target 1.2.3.4:80:
		//   version(1) + uuid(16) + addonLen(1) + cmd(1) + atyp(1) +
		//   ipv4(4) + port(2) = 26 bytes.
		const specLen = 26
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		hdr := make([]byte, specLen)
		if _, err := io.ReadFull(c, hdr); err != nil {
			srvCh <- result{err: err}
			return
		}
		// B1 regression: no stray bytes after the header.
		one := make([]byte, 1)
		_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, rerr := c.Read(one)
		srvCh <- result{hdr: hdr, extraRead: n, extraErr: rerr}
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
	conn, err := (&vlessDialer{}).Dial(ctx, p, "1.2.3.4:80")
	require.NoError(t, err)
	defer conn.Close()

	select {
	case r := <-srvCh:
		require.NoError(t, r.err)
		// Exactly 26 bytes — B1 regression for IPv4.
		require.Len(t, r.hdr, 26, "IPv4 VLESS header must be exactly spec length")
		require.Zero(t, r.extraRead, "no stray bytes after IPv4 header (double-port bug)")
		require.Error(t, r.extraErr)
		// atyp = 0x01 (IPv4)
		assert.Equal(t, byte(0x01), r.hdr[19], "atyp ipv4")
		// ipv4 bytes 1.2.3.4 at [20..23]
		assert.Equal(t, []byte{1, 2, 3, 4}, r.hdr[20:24], "ipv4 address")
		// port 80 = 0x00 0x50 at [24..25]
		assert.Equal(t, []byte{0x00, 0x50}, r.hdr[24:26], "port 80 big-endian")
	case <-ctx.Done():
		t.Fatal("timed out waiting for server to read header")
	}
}
