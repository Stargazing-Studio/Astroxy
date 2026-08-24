package entry

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReadCONNECTRequest verifies parsing of a CONNECT request.
func TestReadCONNECTRequest(t *testing.T) {
	body := "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"
	r := bufio.NewReader(bytes.NewReader([]byte(body)))
	target, _, err := readCONNECTRequest(r)
	require.NoError(t, err)
	assert.Equal(t, "example.com:443", target)
}

// TestReadCONNECTRequestBadMethod verifies non-CONNECT is rejected.
func TestReadCONNECTRequestBadMethod(t *testing.T) {
	r := bufio.NewReader(bytes.NewReader([]byte("GET / HTTP/1.1\r\n\r\n")))
	_, _, err := readCONNECTRequest(r)
	assert.Error(t, err)
}

// TestReadCONNECTRequestMalformed verifies a bad line is rejected.
func TestReadCONNECTRequestMalformed(t *testing.T) {
	r := bufio.NewReader(bytes.NewReader([]byte("garbage")))
	_, _, err := readCONNECTRequest(r)
	assert.Error(t, err)
}

// TestReadCONNECTRequestProxyAuth verifies the Proxy-Authorization header is
// surfaced (case-insensitively) to the caller for constant-time comparison.
func TestReadCONNECTRequestProxyAuth(t *testing.T) {
	body := "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nproxy-authorization: Basic c2VjcmV0\r\n\r\n"
	r := bufio.NewReader(bytes.NewReader([]byte(body)))
	_, auth, err := readCONNECTRequest(r)
	require.NoError(t, err)
	assert.Equal(t, "Basic c2VjcmV0", auth)
}

// TestSocks5HandshakeEndToEnd drives the server handshake against a client
// handshake to verify they interoperate for a domain target.
func TestSocks5HandshakeEndToEnd(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, "")
		errCh <- err
	}()

	require.NoError(t, socks5ClientHandshake(client, "example.com:443", "", ""))
	require.NoError(t, <-errCh)
}

// TestSocks5HandshakeIPv4 verifies an IPv4 target round-trips.
func TestSocks5HandshakeIPv4(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	errCh := make(chan error, 1)
	go func() {
		_, err := socks5Handshake(server, "")
		errCh <- err
	}()

	require.NoError(t, socks5ClientHandshake(client, "1.2.3.4:80", "", ""))
	require.NoError(t, <-errCh)
}

// TestReadHTTPConnectReply verifies a 200 reply is accepted.
func TestReadHTTPConnectReply(t *testing.T) {
	err := readHTTPConnectReply(bytes.NewReader([]byte("HTTP/1.1 200 OK\r\n\r\n")))
	assert.NoError(t, err)
}

// TestReadHTTPConnectReplyFailed verifies a non-2xx is rejected.
func TestReadHTTPConnectReplyFailed(t *testing.T) {
	err := readHTTPConnectReply(bytes.NewReader([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n")))
	assert.Error(t, err)
}

// TestDrainConn verifies buffered bytes are read before the underlying conn.
func TestDrainConn(t *testing.T) {
	br := bufio.NewReader(bytes.NewReader([]byte("hello world")))
	c := &drainConn{r: br, Conn: &singleConn{data: []byte("rest")}}
	buf := make([]byte, 5)
	n, err := c.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, 5, n)
	assert.Equal(t, "hello", string(buf))
}

// singleConn is a net.Conn that returns fixed data on Read then EOF.
type singleConn struct {
	data []byte
	off  int
}

func (s *singleConn) Read(p []byte) (int, error) {
	if s.off >= len(s.data) {
		return 0, io.EOF
	}
	n := copy(p, s.data[s.off:])
	s.off += n
	return n, nil
}
func (s *singleConn) Write([]byte) (int, error)        { return 0, io.EOF }
func (s *singleConn) Close() error                     { return nil }
func (s *singleConn) LocalAddr() net.Addr              { return nil }
func (s *singleConn) RemoteAddr() net.Addr             { return nil }
func (s *singleConn) SetDeadline(time.Time) error      { return nil }
func (s *singleConn) SetReadDeadline(time.Time) error  { return nil }
func (s *singleConn) SetWriteDeadline(time.Time) error { return nil }
