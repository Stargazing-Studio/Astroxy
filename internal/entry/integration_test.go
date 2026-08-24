package entry

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// echoTarget listens on an ephemeral port and echoes any bytes it receives
// back to the sender, then closes. It returns the listen address and a done
// channel closed when the single accepted connection finishes.
func echoTarget(t *testing.T) (addr string, done chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done = make(chan struct{})
	go func() {
		defer close(done)
		defer ln.Close()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()
	return ln.Addr().String(), done
}

// httpUpstream accepts a connection as an HTTP CONNECT proxy: reads the
// CONNECT request, replies 200, then dials the real target and pipes both
// directions. It models the node the forwarder dials through.
func httpUpstream(t *testing.T) (addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				// "CONNECT host:port HTTP/1.1"
				parts := strings.SplitN(strings.TrimRight(line, "\r\n"), " ", 3)
				if len(parts) < 2 {
					return
				}
				target := parts[1]
				for {
					hl, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if hl == "\r\n" || hl == "\n" {
						break
					}
				}
				up, err := net.Dial("tcp", target)
				if err != nil {
					_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
					return
				}
				defer up.Close()
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\n\r\n"))
				// Drain any buffered bytes first.
				if n := br.Buffered(); n > 0 {
					buf := make([]byte, n)
					_, _ = br.Read(buf)
					_, _ = up.Write(buf)
				}
				pipe(c, up, 5*time.Minute)
			}(c)
		}
	}()
	return ln.Addr().String()
}

// socksUpstream accepts a connection as a SOCKS5 proxy, performs the server
// handshake, dials the real target, and pipes both directions.
func socksUpstream(t *testing.T) (addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				target, err := socks5Handshake(c, "")
				if err != nil {
					return
				}
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				pipe(c, up, 5*time.Minute)
			}(c)
		}
	}()
	return ln.Addr().String()
}

// dialToUpstream is a Dialer whose DialContext ignores the requested address
// and always dials the configured upstream proxy. This lets the tcpForwarder
// dial "through" a node modeled by httpUpstream/socksUpstream.
type dialToUpstream struct {
	upstream string
}

func (d *dialToUpstream) DialContext(_ context.Context, _, _ string) (net.Conn, error) {
	return net.Dial("tcp", d.upstream)
}

// TestServeHTTPReal drives the full HTTP CONNECT server: a real client issues
// CONNECT, the entry service selects a node (whose address is irrelevant
// because the dialer redirects to httpUpstream), the forwarder issues CONNECT
// to the upstream which dials the real echo target, and bytes echo back.
func TestServeHTTPReal(t *testing.T) {
	target, echoDone := echoTarget(t)
	defer func() { <-echoDone }()
	up := httpUpstream(t)

	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP, Host: "127.0.0.1", Port: 1}}}
	rec := newStubRecorder()
	fw := &tcpForwarder{dialer: &dialToUpstream{upstream: up}}
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin, AllowPrivateTargets: true}
	svc := New(cfg, src, WithForwarder(fw), WithRecorder(rec), WithBlacklister(&stubBlacklister{}))
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "200", "expected HTTP 200 from the upstream, got %q", line)
	// Drain remaining headers.
	for {
		hl, err := br.ReadString('\n')
		require.NoError(t, err)
		if hl == "\r\n" || hl == "\n" {
			break
		}
	}
	// Tunnel bytes; echo target echoes.
	_, err = conn.Write([]byte("hello"))
	require.NoError(t, err)
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 5)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(buf))

	// Closing the client lets the handler drain and record success.
	_ = conn.Close()
	require.Eventually(t, func() bool { return rec.Successes("n1") == 1 }, 2*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return rec.Actives("n1") == 0 }, 2*time.Second, 5*time.Millisecond)
}

// TestServeSOCKSReal drives the full SOCKS5 server end-to-end through the
// default forwarder + socksUpstream + echo target.
func TestServeSOCKSReal(t *testing.T) {
	target, echoDone := echoTarget(t)
	defer func() { <-echoDone }()
	up := socksUpstream(t)

	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeSocks5, Host: "127.0.0.1", Port: 1}}}
	rec := newStubRecorder()
	fw := &tcpForwarder{dialer: &dialToUpstream{upstream: up}}
	cfg := Config{SOCKSPort: pickPort(t), Strategy: StrategyRoundRobin, AllowPrivateTargets: true}
	svc := New(cfg, src, WithForwarder(fw), WithRecorder(rec), WithBlacklister(&stubBlacklister{}))
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, socks5ClientHandshake(conn, target, "", ""))
	_, err = conn.Write([]byte("hello"))
	require.NoError(t, err)
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 5)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(buf))
	_ = conn.Close()
	require.Eventually(t, func() bool { return rec.Successes("n1") == 1 }, 2*time.Second, 5*time.Millisecond)
}

// TestJoinHostPort verifies the allowLan behavior.
func TestJoinHostPort(t *testing.T) {
	assert.Equal(t, "127.0.0.1:8080", joinHostPort("0.0.0.0", 8080, false))
	assert.Equal(t, "0.0.0.0:8080", joinHostPort("", 8080, true))
	assert.Equal(t, "192.168.1.1:1080", joinHostPort("192.168.1.1", 1080, true))
}

// TestStopIdempotent verifies Stop is safe to call without Start.
func TestStopIdempotent(t *testing.T) {
	svc := New(Config{}, &stubSource{})
	svc.Stop()
	h, socks := svc.Active()
	assert.False(t, h)
	assert.False(t, socks)
}

// TestStartListenError verifies a bind failure surfaces an error.
func TestStartListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	svc := New(Config{HTTPPort: port}, &stubSource{})
	err = svc.Start(context.Background())
	assert.Error(t, err)
	svc.Stop()
}
