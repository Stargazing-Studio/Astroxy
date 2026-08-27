package entry

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestNoopRecorder verifies the noop recorder methods are callable and safe.
func TestNoopRecorder(t *testing.T) {
	var r noopRecorder
	r.RecordTraffic("x", 1, 2)
	r.RecordSuccess("x")
	assert.Equal(t, int64(0), r.RecordFailure("x"))
	r.ResetFailStreak("x")
	r.IncActive("x")
	r.DecActive("x")
}

// TestNetDialer verifies the default dialer dials a real listener.
func TestNetDialer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_ = c.Close()
	}()
	c, err := netDialer{}.DialContext(context.Background(), "tcp", ln.Addr().String())
	require.NoError(t, err)
	defer c.Close()
}

// TestWithDialer verifies the option wires a custom dialer into the forwarder.
func TestWithDialer(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP, Host: "127.0.0.1", Port: 1}}}
	d := &dialToUpstream{upstream: "127.0.0.1:1"} // intentionally unreachable
	svc := New(Config{}, src, WithDialer(d))
	require.NotNil(t, svc.forwarder)
	// WithDialer only sets a dialer if no forwarder was set; verify a custom
	// forwarder takes precedence.
	svc2 := New(Config{}, src, WithForwarder(&stubForwarder{}), WithDialer(d))
	_, ok := svc2.forwarder.(*stubForwarder)
	assert.True(t, ok)
}

// TestSocks5HandshakeBadVersion verifies a non-v5 greeting is rejected.
func TestSocks5HandshakeBadVersion(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() { _, _ = server.Write([]byte{0x04, 0x01, 0x00}) }()
	_, err := socks5Handshake(client, "")
	assert.Error(t, err)
}

// TestSocks5ClientHandshakeBadPort verifies a bad port string is rejected.
func TestSocks5ClientHandshakeBadPort(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	err := socks5ClientHandshake(client, "example.com:notaport", "", "")
	assert.Error(t, err)
}

// TestReadCONNECTRequestEOF verifies a short read is an error.
func TestReadCONNECTRequestEOF(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("CONNECT x"))
	_, _, err := readCONNECTRequest(r)
	assert.Error(t, err)
}

// TestItoaE verifies the int->string helper handles negative and zero.
func TestItoaE(t *testing.T) {
	assert.Equal(t, "0", itoaE(0))
	assert.Equal(t, "8080", itoaE(8080))
	assert.Equal(t, "-1", itoaE(-1))
}

// TestServiceNilRecorderSafe verifies a nil recorder falls back to noop.
func TestServiceNilRecorderSafe(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{up: 1, down: 2}
	svc := New(Config{}, src, WithForwarder(fw)) // no WithRecorder
	svc.handleConnection(context.Background(), &fakeConn{}, "x:443", "", nil)
	// No panic; forwarder was still called.
	assert.Equal(t, 1, fw.calls)
}
