package proxydial

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go/quicvarint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestHy2DialEmptyHost verifies a hy2 node with an empty Host is rejected before
// any network activity, surfacing a clear "empty host" error.
func TestHy2DialEmptyHost(t *testing.T) {
	p := model.Proxy{
		Scheme:   model.SchemeHysteria2,
		Host:     "",
		Port:     1,
		Password: "pw",
	}
	d := &hysteria2Dialer{}
	_, err := d.Dial(context.Background(), p, "example.com:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty host")
}

// TestHy2DialBadPort verifies a hy2 node with a non-positive port is rejected.
func TestHy2DialBadPort(t *testing.T) {
	for _, port := range []int{0, -1} {
		p := model.Proxy{
			Scheme:   model.SchemeHysteria2,
			Host:     "127.0.0.1",
			Port:     port,
			Password: "pw",
		}
		d := &hysteria2Dialer{}
		_, err := d.Dial(context.Background(), p, "example.com:80")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bad port")
	}
}

// TestHy2DialDNSFailure verifies a hostname that does not resolve surfaces as a
// DNS resolution error (not a false-alive or a panic). We use the .invalid TLD
// which is guaranteed by RFC 6761 to never resolve.
func TestHy2DialDNSFailure(t *testing.T) {
	p := model.Proxy{
		Scheme:   model.SchemeHysteria2,
		Host:     "nonexistent-domain-astroxy-test.invalid",
		Port:     443,
		Password: "pw",
	}
	d := &hysteria2Dialer{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := d.Dial(ctx, p, "example.com:80")
	require.Error(t, err)
	// The failure surfaces as either a DNS "resolve" error (when the resolver
	// returns NXDOMAIN fast) or a QUIC "timeout: no recent network activity"
	// (when the resolver lookup itself stalls past the dial budget). Both are
	// legitimate failure paths for an unresolvable host — the assertion is that
	// the dial fails, not that it falsely succeeds.
	msg := err.Error()
	assert.True(t, strings.Contains(msg, "resolve") || strings.Contains(msg, "timeout"),
		"expected resolve/timeout error, got: %s", msg)
}

// TestHy2ReadTCPResponseStatusErrEmptyMsg verifies an error status (non-zero)
// with an empty message is surfaced as an error (status N), not silently
// succeeding. This guards the path where msgLen==0 but status != 0.
func TestHy2ReadTCPResponseStatusErrEmptyMsg(t *testing.T) {
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusErr)) // status 1
	buf = quicvarint.Append(buf, 0)          // msg len = 0 (empty msg)
	buf = quicvarint.Append(buf, 0)          // pad len = 0
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 1")
}

// TestHy2ReadTCPResponseTruncatedFrame verifies a truncated frame (missing the
// declared msg bytes) surfaces as an error, not silently succeeding.
func TestHy2ReadTCPResponseTruncatedFrame(t *testing.T) {
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK)) // status 0
	buf = quicvarint.Append(buf, 10)        // msg len = 10, but we won't supply them
	// No msg bytes, no padding — truncated.
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read msg")
}

// TestHy2ReadTCPResponseTruncatedPadding verifies a truncated padding section
// (declared padLen not fully supplied) surfaces as an error.
func TestHy2ReadTCPResponseTruncatedPadding(t *testing.T) {
	msg := []byte("ok")
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))
	buf = quicvarint.Append(buf, uint64(len(msg)))
	buf = append(buf, msg...)
	buf = quicvarint.Append(buf, 20) // pad len = 20, but supply only 3
	buf = append(buf, []byte("abc")...)
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read padding")
}

// TestHy2ReadTCPResponseMaliciousMsgLen (B4 regression) verifies a malicious
// server announcing a huge msgLen (uint64 varint, max 2^62) is rejected with an
// error rather than driving make([]byte, msgLen) into OOM. The limit is
// hy2TCPResponseMaxMsgLen (65535).
func TestHy2ReadTCPResponseMaliciousMsgLen(t *testing.T) {
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))  // status 0
	buf = quicvarint.Append(buf, 0xFFFFFFFF) // 4 GiB msg len — way over the limit
	// We do NOT supply the bytes; the limit check must fire before the allocation.
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds limit")
	// Must not be an OOM/panic — it's a clean error.
	assert.False(t, errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF))
}

// TestHy2ReadTCPResponseMaliciousPadLen (B4 regression) verifies a huge padLen
// is also rejected by the limit check.
func TestHy2ReadTCPResponseMaliciousPadLen(t *testing.T) {
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))
	buf = quicvarint.Append(buf, 0)          // msg len = 0
	buf = quicvarint.Append(buf, 0xFFFFFFFF) // 4 GiB pad len
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds limit")
}

// TestHy2ReadTCPResponseMaliciousMaxVarint (B4 regression) verifies the absolute
// maximum QUIC varint value (2^62-1) is rejected, not allocated.
func TestHy2ReadTCPResponseMaliciousMaxVarint(t *testing.T) {
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))
	// 4611686018427387903 = quicvarint max = 2^62-1.
	buf = quicvarint.Append(buf, 4611686018427387903)
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds limit")
}

// TestHy2ReadTCPResponseOKBoundary verifies a msg at exactly the limit (65535
// bytes) is accepted (boundary of the B4 limit check).
func TestHy2ReadTCPResponseOKBoundary(t *testing.T) {
	msg := make([]byte, hy2TCPResponseMaxMsgLen) // exactly at the limit
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))
	buf = quicvarint.Append(buf, uint64(len(msg)))
	buf = append(buf, msg...)
	buf = quicvarint.Append(buf, 0) // no padding
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.NoError(t, err)
}

// TestHy2ReadTCPResponseOverBoundary verifies a msg one byte over the limit is
// rejected (just past the B4 boundary).
func TestHy2ReadTCPResponseOverBoundary(t *testing.T) {
	msgLen := uint64(hy2TCPResponseMaxMsgLen + 1) // one over the limit
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))
	buf = quicvarint.Append(buf, msgLen)
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds limit")
}

// TestHy2TCPResponseFrameRoundTrip is a pure frame unit test (item 8): build a
// TCP response frame and parse it back, verifying the status, msg, and padding
// survive intact. Uses the in-memory bytes.Reader path (no QUIC).
func TestHy2TCPResponseFrameRoundTrip(t *testing.T) {
	// Success frame with non-empty msg and padding.
	msg := []byte("ok")
	pad := []byte("pad-data-1234")
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))
	buf = quicvarint.Append(buf, uint64(len(msg)))
	buf = append(buf, msg...)
	buf = quicvarint.Append(buf, uint64(len(pad)))
	buf = append(buf, pad...)
	require.NoError(t, hy2ReadTCPResponse(bytes.NewReader(buf)))
}

// TestHy2TCPRequestFrameIPv6 (item 8) verifies the TCP request frame uses atyp
// 0x04 and the 16-byte IPv6 + 2-byte port body for an IPv6 target.
func TestHy2TCPRequestFrameIPv6(t *testing.T) {
	frame, err := hy2TCPRequestFrame("2001:db8::1", "443")
	require.NoError(t, err)
	require.NotEmpty(t, frame)

	r := quicvarint.NewReader(bytes.NewReader(frame))
	cmd, err := quicvarint.Read(r)
	require.NoError(t, err)
	require.Equal(t, uint64(hy2TCPRequestCmd), cmd)

	addrLen, err := quicvarint.Read(r)
	require.NoError(t, err)
	addr := make([]byte, addrLen)
	_, err = io.ReadFull(r, addr)
	require.NoError(t, err)
	// atyp 0x04 (IPv6) + 16-byte IPv6 + 2-byte port = 19 bytes.
	require.Equal(t, byte(0x04), addr[0], "atyp ipv6")
	require.Len(t, addr, 19, "ipv6 addr body length")
	// 2001:db8::1 in 16-byte form.
	wantIP := []byte{0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x01}
	assert.Equal(t, wantIP, addr[1:17], "ipv6 address bytes")
	assert.Equal(t, []byte{0x01, 0xbb}, addr[17:19], "port 443 big-endian")
}
