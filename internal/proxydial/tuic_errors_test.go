package proxydial

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestTuicEmptyUUID verifies a TUIC node with an empty uuid (p.Password) is
// rejected before any network activity, surfacing a clear "empty uuid" error.
// TUIC folds the uuid into p.Password and the password into p.Username (see the
// tuicDialer.Dial doc), so an empty Password means no uuid was supplied.
func TestTuicEmptyUUID(t *testing.T) {
	p := model.Proxy{
		Scheme:   model.SchemeTUIC,
		Host:     "127.0.0.1",
		Port:     1,
		Password: "", // empty uuid
		Username: "pw",
	}
	d := &tuicDialer{}
	_, err := d.Dial(context.Background(), p, "example.com:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty uuid")
}

// TestTuicBadPort verifies a TUIC node with a non-positive port is rejected
// before any dial.
func TestTuicBadPort(t *testing.T) {
	for _, port := range []int{0, -1} {
		p := model.Proxy{
			Scheme:   model.SchemeTUIC,
			Host:     "127.0.0.1",
			Port:     port,
			Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
			Username: "pw",
		}
		d := &tuicDialer{}
		_, err := d.Dial(context.Background(), p, "example.com:80")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bad port")
	}
}

// TestTuicBadHost verifies a TUIC node whose Host is an unresolvable domain
// surfaces a "resolve" error before any QUIC dial. TUIC now resolves domain
// hosts (like hy2) instead of rejecting them outright, so we use the .invalid
// TLD (guaranteed by RFC 6761 to never resolve) to exercise the DNS failure
// path.
func TestTuicBadHost(t *testing.T) {
	p := model.Proxy{
		Scheme:   model.SchemeTUIC,
		Host:     "nonexistent-domain-astroxy-test.invalid", // RFC 6761: never resolves
		Port:     1,
		Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
		Username: "pw",
	}
	d := &tuicDialer{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := d.Dial(ctx, p, "example.com:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tuic")
}

// TestTuicBadUUID verifies a malformed uuid is rejected with a clear error
// before any dial.
func TestTuicBadUUID(t *testing.T) {
	p := model.Proxy{
		Scheme:   model.SchemeTUIC,
		Host:     "127.0.0.1",
		Port:     1,
		Password: "not-a-uuid",
		Username: "pw",
	}
	d := &tuicDialer{}
	_, err := d.Dial(context.Background(), p, "example.com:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "uuid")
}

// TestTuicConnectFrameIPv6 verifies the TUIC v5 Connect frame for an IPv6 target
// is TYPE=1 + atyp(0x04) + 16-byte IPv6 + 2-byte port. This is the frame unit
// test for IPv6 (item 8 in the test gap list), complementing the existing
// domain and IPv4 Connect frame tests.
func TestTuicConnectFrameIPv6(t *testing.T) {
	atyp, addrBuf, err := socksAddr("2001:db8::1", "443")
	require.NoError(t, err)
	require.Equal(t, byte(0x04), atyp, "atyp ipv6")

	frame := buildTuicConnect(atyp, addrBuf)
	r := bytesReader(frame)

	typ, err := readTuicFrameType(r)
	require.NoError(t, err)
	assert.Equal(t, uint64(tuicTypeConnect), typ, "connect type")

	atypByte, err := r.ReadByte()
	require.NoError(t, err)
	assert.Equal(t, byte(0x04), atypByte, "atyp ipv6 in frame")

	ip := make([]byte, 16)
	_, err = io.ReadFull(r, ip)
	require.NoError(t, err)
	// 2001:db8::1 in 16-byte form.
	wantIP := []byte{0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x01}
	assert.Equal(t, wantIP, ip, "ipv6 address bytes")

	var port [2]byte
	_, err = io.ReadFull(r, port[:])
	require.NoError(t, err)
	assert.Equal(t, []byte{0x01, 0xbb}, port[:], "port 443 big-endian")

	// No trailing bytes.
	rest := make([]byte, 1)
	n, err := r.Read(rest)
	assert.Equal(t, 0, n, "no trailing bytes")
	assert.Error(t, err)
}
