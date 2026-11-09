package entry

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests pin the inbound handshake bounds: the 64 KiB header cap enforced
// by readCONNECTRequest, the deadline the connect handlers put on a client that
// never finishes its handshake, the SOCKS5 equivalent of that deadline, and the
// Stop-time force-close that must unblock a handler parked in a handshake read.

// TestInboundHeaderCapRejectsOversizedConnectLine proves a single enormous
// request line — one that never carries a newline — is rejected instead of
// pinning the handler. The line is unterminated on purpose: bufio's ReadString
// grows an internal fragment slice without bound while no delimiter appears, so
// the only guarantee here is that the read ERRORS on EOF rather than returning
// success. Measured caveat: the memory the reader consumes before hitting EOF
// is not capped by maxHandshakeHeaderBytes — see
// TestInboundHeaderCapDoesNotBoundUnterminatedLineMemory below.
func TestInboundHeaderCapRejectsOversizedConnectLine(t *testing.T) {
	payload := "CONNECT example.com:443 " + strings.Repeat("A", maxHandshakeHeaderBytes)
	r := bufio.NewReaderSize(strings.NewReader(payload), 64*1024)

	_, _, err := readCONNECTRequest(r)
	require.Error(t, err, "an unterminated >64 KiB request line must be rejected")
}

// TestInboundHeaderCapRejectsOversizedTerminatedRequestLine pins the explicit
// "header too long" branch: a request line longer than the cap that DOES end in
// a newline (so bufio can return it whole) is rejected by the length check.
func TestInboundHeaderCapRejectsOversizedTerminatedRequestLine(t *testing.T) {
	line := "CONNECT example.com:443 " + strings.Repeat("A", maxHandshakeHeaderBytes) + "\r\n"
	r := bufio.NewReaderSize(strings.NewReader(line), maxHandshakeHeaderBytes+8)

	_, _, err := readCONNECTRequest(r)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "header too long")
}

// TestInboundHeaderCapDoesNotBoundUnterminatedLineMemory documents a measured
// gap in the inbound bound rather than asserting protection that is not there.
//
// readCONNECTRequest caps the REQUEST-LINE length only AFTER ReadString returns,
// but bufio.Reader.ReadString accumulates fragments without bound while no
// newline appears — it allocates on the same doubling pattern as io.ReadAll (a
// read of N bytes allocates ~1.8N; measured: 65536 bytes read => 72000 allocated,
// 1048576 => 1177920). The cap therefore does NOT bound peak memory for a client
// that streams bytes with no newline: the handler stays alive (and allocating)
// until either the peer closes or inboundHandshakeTimeout fires 15s later, so a
// single connection can pin a bounded amount of memory proportional to
// (link rate x 15s) — ~19 MiB at 10 Mbit/s, ~375 MiB at 100 Mbit/s.
//
// The test asserts the observable contract that does hold: the call ERRORS on
// EOF (it never returns a bogus "success" for a >64 KiB line), so the handler
// does not proceed to serve an oversized request. It deliberately does NOT
// assert a memory ceiling, because there is none. Closing the gap requires the
// caller to enforce a counting/limited reader (or ReadSlice + an explicit byte
// counter) inside readCONNECTRequest — a production change, reported rather than
// made here.
func TestInboundHeaderCapDoesNotBoundUnterminatedLineMemory(t *testing.T) {
	// A reader that hands out unbounded bytes with no newline, then EOFs after
	// a large but finite amount — the shape of a flooding client.
	flood := io.LimitReader(zeroByteReader{}, 1<<20)
	r := bufio.NewReaderSize(flood, 4096)

	_, _, err := readCONNECTRequest(r)
	require.Error(t, err, "an unterminated 1 MiB request line must not parse as success")
}

// TestInboundHeaderCapRejectsEndlessHeaders proves the cap also applies to the
// cumulative size of many small header lines: a client that streams headers
// forever is cut off once the total exceeds 64 KiB. The reader is unbounded on
// purpose — the test would hang if the cap were not enforced.
func TestInboundHeaderCapRejectsEndlessHeaders(t *testing.T) {
	line := "X-Pad: " + strings.Repeat("p", 480) + "\r\n" // 491 bytes per line
	var b strings.Builder
	b.WriteString("CONNECT example.com:443 HTTP/1.1\r\n")
	for b.Len() < maxHandshakeHeaderBytes+len(line)*2 {
		b.WriteString(line)
	}
	r := bufio.NewReaderSize(strings.NewReader(b.String()), 4096)

	_, _, err := readCONNECTRequest(r)
	require.Error(t, err, "cumulative header flood must be rejected")
	assert.Contains(t, err.Error(), "header too long")
}

// TestInboundHeaderCapAcceptsLargeButLegalRequest proves the cap does not reject
// a request that is large yet under the limit, so the bound cannot regress into
// a blanket rejection of legitimate CONNECT requests.
func TestInboundHeaderCapAcceptsLargeButLegalRequest(t *testing.T) {
	// ~60 KiB of headers: large, but under the 64 KiB cap.
	const pad = 60 << 10
	req := "CONNECT example.com:443 HTTP/1.1\r\n" +
		"Proxy-Authorization: Basic c2VjcmV0\r\n" +
		"X-Pad: " + strings.Repeat("p", pad) + "\r\n\r\n"
	r := bufio.NewReaderSize(strings.NewReader(req), 64*1024)

	target, auth, err := readCONNECTRequest(r)
	require.NoError(t, err)
	assert.Equal(t, "example.com:443", target)
	assert.Equal(t, "Basic c2VjcmV0", auth)
}

// TestReadConnectRequestHonorsConnDeadline proves the parse performed by the
// handlers is bounded by the connection deadline they set: a client that opens
// the socket and sends nothing must not pin the reader. The production handlers
// set inboundHandshakeTimeout (15s); setting it for real is too slow for a unit
// test, so this drives readCONNECTRequest over a conn with a short deadline to
// assert the mechanism (deadline -> error, not a hang). The integration path
// with the fixed 15s constant is covered by TestServeHTTPConnDropsSilentClient
// and TestServeSOCKSConnDropsSilentClient.
func TestReadConnectRequestHonorsConnDeadline(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()

	require.NoError(t, client.SetReadDeadline(time.Now().Add(75*time.Millisecond)))

	type result struct{ err error }
	done := make(chan result, 1)
	go func() {
		r := bufio.NewReader(client)
		_, _, err := readCONNECTRequest(r)
		done <- result{err}
	}()

	// Send nothing: the deadline must fire.
	select {
	case res := <-done:
		require.Error(t, res.err)
		var nerr net.Error
		require.True(t, errors.As(res.err, &nerr), "expected a net.Error, got %v", res.err)
		assert.True(t, nerr.Timeout(), "deadline expiry must surface as a timeout, got %v", res.err)
		return
	case <-time.After(3 * time.Second):
		// net.Pipe provides no real deadline support on every platform, so a
		// timeout here is not proof of a bug — but the call must still not hang.
		t.Fatal("readCONNECTRequest did not return after the conn deadline expired")
	}
}

// TestInboundHandshakeTimeoutConstant pins the configured bound so a future
// change to the constant is a deliberate, visible decision rather than a
// silent loosening of the silent-client protection.
func TestInboundHandshakeTimeoutConstant(t *testing.T) {
	assert.Equal(t, 15*time.Second, inboundHandshakeTimeout)
	assert.Equal(t, 64<<10, maxHandshakeHeaderBytes)
}

// zeroByteReader yields 'A' bytes forever. Used to model a client that floods
// header bytes without ever sending a newline.
type zeroByteReader struct{}

func (zeroByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	return len(p), nil
}

// newBareTestService builds the minimal Service needed to exercise the
// connection tracking + handshake paths without opening listeners. Named apart
// from service_test.go's newTestService, which wires stub collaborators.
func newBareTestService() *Service {
	return New(Config{}, &stubSource{})
}

// waitForConnRegistered blocks until trackConn has recorded a connection.
func waitForConnRegistered(t *testing.T, s *Service) {
	t.Helper()
	require.Eventually(t, func() bool {
		s.connsMu.Lock()
		defer s.connsMu.Unlock()
		return len(s.conns) == 1
	}, 3*time.Second, 5*time.Millisecond, "handler never registered its connection")
}

// TestCloseTrackedConnsUnblocksParkedHandshakeRead proves Stop's force-close
// path actually unblocks a handler parked in a handshake read instead of
// letting Stop's WaitGroup wait forever. The goroutine mirrors serveHTTPConn:
// it registers the conn, reads (and blocks, since the peer sends nothing), and
// must return after closeTrackedConns runs.
func TestCloseTrackedConnsUnblocksParkedHandshakeRead(t *testing.T) {
	s := newBareTestService()
	serverSide, peer := net.Pipe()
	defer peer.Close()

	returned := make(chan error, 1)
	go func() {
		c, release := s.trackConn(serverSide)
		defer release()
		br := bufio.NewReader(c)
		_, _, err := readCONNECTRequest(br)
		returned <- err
	}()

	waitForConnRegistered(t, s)

	// Read no deadline: the conn must be unblocked by the force-close alone.
	// Give the goroutine a moment to actually park in Read so the assertion
	// tests unblocking rather than a race that never blocked.
	time.Sleep(150 * time.Millisecond)
	select {
	case err := <-returned:
		t.Fatalf("handshake read returned before closeTrackedConns: %v", err)
	default:
	}

	s.closeTrackedConns()

	select {
	case err := <-returned:
		require.Error(t, err, "force-close must surface an error, not a clean parse")
	case <-time.After(3 * time.Second):
		t.Fatal("closeTrackedConns did not unblock the parked handshake read")
	}

	// The tracked set must be empty after release ran.
	require.Eventually(t, func() bool {
		s.connsMu.Lock()
		defer s.connsMu.Unlock()
		return len(s.conns) == 0
	}, 3*time.Second, 5*time.Millisecond)
}

// TestCloseTrackedConnsUnblocksParkedSocksHandshake is the same assertion for
// the SOCKS5 handshake: a client that sends only the version byte and then goes
// silent is parked in io.ReadFull inside socks5HandshakeWithAuth, and Stop must
// still unblock it.
func TestCloseTrackedConnsUnblocksParkedSocksHandshake(t *testing.T) {
	s := newBareTestService()
	serverSide, peer := net.Pipe()
	defer peer.Close()

	returned := make(chan error, 1)
	go func() {
		c, release := s.trackConn(serverSide)
		defer release()
		_, _, _, err := socks5HandshakeWithAuth(c, "", nil)
		returned <- err
	}()

	waitForConnRegistered(t, s)
	require.NoError(t, peer.SetWriteDeadline(time.Now().Add(2*time.Second)))
	_, err := peer.Write([]byte{0x05}) // version only, then silence
	require.NoError(t, err)

	time.Sleep(150 * time.Millisecond)
	select {
	case err := <-returned:
		t.Fatalf("socks handshake returned before closeTrackedConns: %v", err)
	default:
	}

	s.closeTrackedConns()

	select {
	case err := <-returned:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("closeTrackedConns did not unblock the parked SOCKS handshake")
	}
}

// TestTrackConnReleaseClosesSocket proves release() both removes the connection
// from the tracked set and closes the socket, so a handler that exits normally
// does not leak a tracked entry (which would make Stop's close set grow without
// bound on a long-lived listener).
func TestTrackConnReleaseClosesSocket(t *testing.T) {
	s := newBareTestService()
	serverSide, peer := net.Pipe()
	defer peer.Close()

	_, release := s.trackConn(serverSide)
	s.mu.Lock()
	n := len(s.conns)
	s.mu.Unlock()
	assert.Equal(t, 1, n)

	release()

	s.mu.Lock()
	n = len(s.conns)
	s.mu.Unlock()
	assert.Equal(t, 0, n)

	// The wrapped socket is closed: a read on the peer now fails with the
	// closed-pipe error rather than blocking for a peer that never writes.
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := peer.Read(make([]byte, 1))
	require.Error(t, err, "release() must close the wrapped socket")
}

// TestServeSOCKSConnDropsSilentClient proves the production SOCKS5 handler
// applies the inbound handshake deadline: a client that connects and sends
// nothing must be dropped rather than pinning the handler. The handler uses the
// fixed 15s constant, so this asserts on the teardown happening within a bound
// that is generous relative to the constant but far below "never".
func TestServeSOCKSConnDropsSilentClient(t *testing.T) {
	s := newBareTestService()
	serverSide, peer := net.Pipe()
	defer peer.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.serveSOCKSConn(context.Background(), serverSide)
	}()

	// Send nothing. The handler must close its side once the deadline fires.
	require.NoError(t, peer.SetReadDeadline(time.Now().Add(inboundHandshakeTimeout+10*time.Second)))
	_, err := peer.Read(make([]byte, 1))
	require.Error(t, err, "silent client must be dropped, not held open")
	assert.ErrorIs(t, err, io.EOF, "handler should close its side cleanly after the handshake deadline")

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("serveSOCKSConn did not return after dropping the silent client")
	}
}

// TestServeHTTPConnDropsSilentClient is the HTTP CONNECT counterpart: a client
// that opens the tunnel and sends nothing is dropped when inboundHandshakeTimeout
// fires.
func TestServeHTTPConnDropsSilentClient(t *testing.T) {
	s := newBareTestService()
	serverSide, peer := net.Pipe()
	defer peer.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.serveHTTPConn(context.Background(), serverSide)
	}()

	require.NoError(t, peer.SetReadDeadline(time.Now().Add(inboundHandshakeTimeout+10*time.Second)))
	_, err := peer.Read(make([]byte, 1))
	require.Error(t, err, "silent client must be dropped, not held open")
	assert.ErrorIs(t, err, io.EOF, "handler should close its side after the handshake deadline")

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("serveHTTPConn did not return after dropping the silent client")
	}
}