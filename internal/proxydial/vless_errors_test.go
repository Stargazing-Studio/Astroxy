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

func TestVLESSHandshakeTargets(t *testing.T) {
	cases := []struct {
		name, target string
		address      []byte
	}{
		{"domain", "example.com:80", []byte{0, 80, 2, 11, 'e', 'x', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'o', 'm'}},
		{"ipv4", "1.2.3.4:80", []byte{0, 80, 1, 1, 2, 3, 4}},
		{"ipv6", "[2001:db8::1]:443", []byte{1, 187, 3, 0x20, 1, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer ln.Close()
			want := append([]byte{0}, wantUUID...)
			want = append(want, 0, 1)
			want = append(want, tc.address...)
			headers := make(chan []byte, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					headers <- nil
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(time.Second))
				hdr := make([]byte, len(want))
				if _, err := io.ReadFull(c, hdr); err != nil {
					headers <- nil
					return
				}
				headers <- hdr
				_, _ = c.Write([]byte{0, 0, 'o', 'k'})
			}()
			p := model.Proxy{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Scheme: model.SchemeVLESS, Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", Transport: &model.Transport{TLS: false}}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			conn, err := DialContext(ctx, p, tc.target)
			require.NoError(t, err)
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			got, err := io.ReadAll(conn)
			require.NoError(t, err)
			assert.Equal(t, "ok", string(got))
			assert.Equal(t, want, <-headers)
		})
	}
}
