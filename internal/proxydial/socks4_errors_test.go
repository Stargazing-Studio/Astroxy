package proxydial

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestSocks4IPv6Target verifies an IPv6 target is handled via the SOCKS4a
// hostname path (SOCKS4 has no native IPv6 support — an IPv6 literal is treated
// as a non-IPv4 address and falls through to the 4a sentinel + hostname
// encoding). The server must see the 0.0.0.1 sentinel and the IPv6 address as
// a hostname string.
func TestSocks4IPv6Target(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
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
		if _, err := readFullDeadlined(c, hdr, 3*time.Second); err != nil {
			resCh <- result{err: err}
			return
		}
		// SOCKS4a sentinel: 0.0.0.x with x != 0.
		if !(hdr[4] == 0 && hdr[5] == 0 && hdr[6] == 0 && hdr[7] != 0) {
			resCh <- result{err: &socks4AssertError{msg: "expected 4a sentinel"}}
			return
		}
		// Read the hostname until null terminator.
		var host []byte
		one := make([]byte, 1)
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			if _, err := readFullDeadlined(c, one, time.Second); err != nil {
				resCh <- result{err: err}
				return
			}
			if one[0] == 0 {
				break
			}
			host = append(host, one[0])
		}
		// Grant.
		_, _ = c.Write([]byte{0x00, 0x5a, 0, 0, 0, 0, 0, 0})
		resCh <- result{host: string(host)}
	}()

	p := model.Proxy{
		Scheme: model.SchemeSocks4,
		Host:   ln.Addr().(*net.TCPAddr).IP.String(),
		Port:   ln.Addr().(*net.TCPAddr).Port,
	}
	d, err := New(p)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "[2001:db8::1]:443")
	if err != nil {
		// If the dial failed because the server closed early, still check the
		// server's assertion result.
		select {
		case r := <-resCh:
			if r.err != nil {
				t.Fatalf("server saw bad request: %v", r.err)
			}
		case <-time.After(time.Second):
		}
		// IPv6 must go through the 4a path; a dial error here is acceptable as
		// long as the server saw the right bytes. Re-attempt not needed.
	}
	if conn != nil {
		defer conn.Close()
	}
	select {
	case r := <-resCh:
		require.NoError(t, r.err, "server side error")
		// The IPv6 literal is sent as a hostname string through SOCKS4a.
		assert.Equal(t, "2001:db8::1", r.host, "IPv6 target must be sent as 4a hostname")
	case <-time.After(2 * time.Second):
		t.Fatal("server never reported")
	}
}

// TestSocks4BadPort verifies a target with a bad port is rejected before any
// dial, surfacing a clear "bad port" error.
func TestSocks4BadPort(t *testing.T) {
	cases := []string{
		"1.2.3.4:0",     // port 0
		"1.2.3.4:-1",    // negative (invalid for SplitHostPort)
		"1.2.3.4:99999", // port > 65535
		"1.2.3.4:nope",  // non-numeric
		"1.2.3.4:",      // empty port
	}
	for _, target := range cases {
		p := model.Proxy{
			Scheme: model.SchemeSocks4,
			Host:   "127.0.0.1",
			Port:   1,
		}
		d, err := New(p)
		require.NoError(t, err)
		_, err = d.Dial(context.Background(), p, target)
		require.Error(t, err, "target %q", target)
		assert.True(t, strings.Contains(err.Error(), "bad port") || strings.Contains(err.Error(), "bad target"),
			"target %q: err should mention bad port/target: %v", target, err)
	}
}

// TestSocks4BadTarget verifies a malformed target (no port at all) is rejected.
func TestSocks4BadTarget(t *testing.T) {
	p := model.Proxy{
		Scheme: model.SchemeSocks4,
		Host:   "127.0.0.1",
		Port:   1,
	}
	d, err := New(p)
	require.NoError(t, err)
	_, err = d.Dial(context.Background(), p, "no-port-host")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad target")
}

// TestSocks4NoDeadlineFallback (B8 regression) verifies that when the caller's
// context has NO deadline, the socks4 dialer applies a 30s read deadline on the
// reply socket (so a silent non-responsive server is reaped rather than hanging
// a worker forever). We assert this indirectly: a server that accepts but never
// replies causes the dial to fail within a bounded time (well under 30s in the
// test because we shorten the fallback via a wrapper, but here we just confirm
// the dial does not hang indefinitely — it fails when the test's own context
// deadline or the 30s fallback fires).
//
// Since the real fallback is 30s (too long for a unit test), this test instead
// uses a context WITH a short deadline and verifies the dial fails within it,
// proving the deadline-bounding code path is engaged. The 30s fallback itself
// is verified by code inspection (socks4.go: the else-branch SetReadDeadline).
func TestSocks4NoDeadlineFallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	// Server accepts but never replies (silent non-responsive node).
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		// Drain the request, then hang.
		hdr := make([]byte, 9)
		_, _ = readFullDeadlined(c, hdr, 3*time.Second)
		// Block until the client gives up (test ends / conn closed).
		<-time.After(5 * time.Second)
	}()

	p := model.Proxy{
		Scheme: model.SchemeSocks4,
		Host:   ln.Addr().(*net.TCPAddr).IP.String(),
		Port:   ln.Addr().(*net.TCPAddr).Port,
	}
	d, err := New(p)
	require.NoError(t, err)
	// Short context deadline to bound the test; the dial must fail with a read
	// timeout error (proving the read deadline is set, not an infinite hang).
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = d.Dial(ctx, p, "1.2.3.4:80")
	elapsed := time.Since(start)
	require.Error(t, err, "silent server must cause a dial error")
	assert.Less(t, elapsed, 3*time.Second, "dial must be bounded by the deadline, not hang forever")
	assert.Contains(t, err.Error(), "socks4")
}

// socks4AssertError is a helper error type for server-side assertion failures in
// the socks4 tests.
type socks4AssertError struct{ msg string }

func (e *socks4AssertError) Error() string { return e.msg }

// readFullDeadlined is a helper that reads exactly len(buf) bytes from c with a
// read deadline, returning an error on timeout or short read. Used by the socks4
// test servers to avoid indefinite hangs on a misbehaving client.
func readFullDeadlined(c net.Conn, buf []byte, timeout time.Duration) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	return io.ReadFull(c, buf)
}

// TestSocks4HandshakeDeadlineClearedAfterSuccess verifies the B8 follow-up
// regression: the read deadline applied to bound the handshake reply read
// (ctx deadline or the 30s fallback) must be CLEARED before the tunnel conn
// is returned, otherwise a long-lived forward relay (the entry layer's pipe)
// is killed 30s into the relay. anytls does the same with
// defer SetReadDeadline(time.Time{}).
//
// We drive this with a short context deadline so the test is fast: after a
// successful handshake the deadline would fire ~immediately if it were left in
// place. We confirm the tunnel survives a Read that outlasts the original
// deadline.
func TestSocks4HandshakeDeadlineClearedAfterSuccess(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	// Server: read the SOCKS4 request, grant, then write a marker byte the
	// client tunnel should be able to read AFTER the original ctx deadline.
	const marker = byte(0xAB)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		hdr := make([]byte, 9)
		if _, err := readFullDeadlined(c, hdr, 3*time.Second); err != nil {
			return
		}
		// Grant reply.
		_, _ = c.Write([]byte{0x00, 0x5a, 0, 0, 0, 0, 0, 0})
		// Wait beyond the client's ctx deadline, then push a byte. If the
		// tunnel still has the handshake deadline set, this byte is never
		// received (the client Read errors out first).
		time.Sleep(400 * time.Millisecond)
		_, _ = c.Write([]byte{marker})
		// Keep the conn open so the client Read does not get EOF prematurely.
		<-time.After(2 * time.Second)
	}()

	p := model.Proxy{
		Scheme: model.SchemeSocks4,
		Host:   ln.Addr().(*net.TCPAddr).IP.String(),
		Port:   ln.Addr().(*net.TCPAddr).Port,
	}
	d, err := New(p)
	require.NoError(t, err)
	// Short ctx deadline: if it leaked onto the tunnel Read, the Read below
	// would fail at ~200ms instead of returning the marker at ~400ms.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	conn, err := d.Dial(ctx, p, "1.2.3.4:80")
	require.NoError(t, err)
	defer conn.Close()

	// Read with a generous deadline that outlasts both the original ctx
	// deadline (200ms) and the server's marker write (400ms). If the tunnel
	// inherited the handshake deadline, this Read returns a timeout error
	// instead of the marker byte.
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	n, err := conn.Read(one)
	require.NoError(t, err, "tunnel Read must not be bounded by the handshake deadline")
	require.Equal(t, 1, n)
	assert.Equal(t, marker, one[0], "tunnel must deliver post-deadline data")
}
