package entry

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/stretchr/testify/require"
)

func TestMultiPortForwardsThroughRealUpstream(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "through the pool")
	}))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		remote, err := net.DialTimeout("tcp", r.Host, time.Second)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer remote.Close()
		client, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		_, _ = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		_, _, _ = pipe(&drainConn{Conn: client, r: buffered.Reader}, remote, time.Second)
	}))
	defer upstream.Close()
	host, rawPort, err := net.SplitHostPort(upstream.Listener.Addr().String())
	require.NoError(t, err)
	upPort, err := strconv.Atoi(rawPort)
	require.NoError(t, err)
	port := freePortRange(t, 2)
	svc := New(Config{EnableMultiPort: true, PortRangeStart: port, PortRangeEnd: port + 1, AllowPrivateTargets: true},
		&stubSource{nodes: []model.Proxy{{ID: "upstream", Scheme: model.SchemeHTTP, Host: host, Port: upPort}}})
	require.NoError(t, svc.Start(context.Background()))
	t.Cleanup(svc.Stop)
	for p := port; p <= port+1; p++ {
		for _, scheme := range []string{model.SchemeHTTP, model.SchemeSocks5} {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			conn, err := proxydial.DialContext(ctx, model.Proxy{Scheme: scheme, Host: "127.0.0.1", Port: p}, target.Listener.Addr().String())
			cancel()
			require.NoError(t, err)
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: local-test\r\nConnection: close\r\n\r\n")
			require.NoError(t, err)
			response, err := http.ReadResponse(bufio.NewReader(conn), nil)
			require.NoError(t, err)
			body, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			_ = conn.Close()
			require.NoError(t, err)
			require.Equal(t, "through the pool", string(body))
		}
	}
}

func freePortRange(t *testing.T, count int) int {
	t.Helper()
	for range 100 {
		first := pickPort(t)
		if first+count > 65536 {
			continue
		}
		var reserved []net.Listener
		for port := first; port < first+count; port++ {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				break
			}
			reserved = append(reserved, ln)
		}
		for _, ln := range reserved {
			_ = ln.Close()
		}
		if len(reserved) == count {
			return first
		}
	}
	t.Fatal("could not reserve contiguous test ports")
	return 0
}

type multiPortEcho struct{}

func (multiPortEcho) Forward(_ context.Context, c net.Conn, node model.Proxy, _ string) (uint64, uint64, error) {
	if _, err := fmt.Fprintln(c, node.ID); err != nil {
		return 0, 0, err
	}
	n, err := io.Copy(c, c)
	return uint64(n), uint64(n), err
}

func TestMultiPortProtocolsAuthAndLivePolicy(t *testing.T) {
	port := freePortRange(t, 2)
	cfg := Config{BindAddress: "127.0.0.1", EnableMultiPort: true, PortRangeStart: port, PortRangeEnd: port + 1,
		AuthToken: "multi-test-token", PreferredRegions: "Europe", AllowPrivateTargets: true}
	svc := New(cfg, &stubSource{nodes: []model.Proxy{{ID: "de", Country: "DE"}, {ID: "us", Country: "US"}}}, WithForwarder(multiPortEcho{}))
	t.Cleanup(svc.Stop)
	require.False(t, svc.Disabled())
	require.NoError(t, svc.Start(context.Background()))
	h, s := svc.Active()
	require.True(t, h)
	require.True(t, s)
	require.Equal(t, []int{port, port + 1}, svc.ListenerStatus().MixedPorts)
	for _, region := range []struct{ name, node string }{{"Europe", "de"}, {"North America", "us"}} {
		cfg.PreferredRegions = region.name
		svc.UpdateConfig(cfg)
		for p := port; p <= port+1; p++ {
			for _, scheme := range []string{model.SchemeHTTP, model.SchemeSocks5} {
				t.Run(fmt.Sprintf("%s/%s/%d", region.name, scheme, p), func(t *testing.T) {
					proxy := model.Proxy{Scheme: scheme, Host: "127.0.0.1", Port: p, Username: "client", Password: "wrong"}
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					conn, err := proxydial.DialContext(ctx, proxy, "example.com:443")
					if conn != nil {
						_ = conn.Close()
					}
					require.Error(t, err)
					proxy.Password = cfg.AuthToken
					conn, err = proxydial.DialContext(ctx, proxy, "example.com:443")
					require.NoError(t, err)
					defer conn.Close()
					require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
					reader := bufio.NewReader(conn)
					id, err := reader.ReadString('\n')
					require.NoError(t, err)
					require.Equal(t, region.node+"\n", id)
					_, err = io.WriteString(conn, "tunnel payload\n")
					require.NoError(t, err)
					got, err := reader.ReadString('\n')
					require.NoError(t, err)
					require.Equal(t, "tunnel payload\n", got)
				})
			}
		}
	}
}

func TestSOCKSPipelinedPayloadSurvivesDedicatedAndMixedListeners(t *testing.T) {
	port := freePortRange(t, 2)
	svc := New(Config{SOCKSPort: port, EnableMultiPort: true, PortRangeStart: port + 1, PortRangeEnd: port + 1, AllowPrivateTargets: true},
		&stubSource{nodes: []model.Proxy{{ID: "node"}}}, WithForwarder(multiPortEcho{}))
	require.NoError(t, svc.Start(context.Background()))
	t.Cleanup(svc.Stop)
	for p := port; p <= port+1; p++ {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		request := []byte{5, 1, 0, 5, 1, 0, 1, 8, 8, 8, 8, 1, 187}
		_, err = conn.Write(append(request, []byte("early payload\n")...))
		require.NoError(t, err)
		reader := bufio.NewReader(conn)
		reply := make([]byte, 12)
		_, err = io.ReadFull(reader, reply)
		require.NoError(t, err)
		require.Equal(t, append([]byte{5, 0}, socks5SuccessReply...), reply)
		id, err := reader.ReadString('\n')
		require.NoError(t, err)
		require.Equal(t, "node\n", id)
		got, err := reader.ReadString('\n')
		require.NoError(t, err)
		require.Equal(t, "early payload\n", got)
		_ = conn.Close()
	}
}

func TestMultiPortConflictRollsBackAllListeners(t *testing.T) {
	port := freePortRange(t, 3)
	busy, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port+2))
	require.NoError(t, err)
	defer busy.Close()
	svc := New(Config{HTTPPort: port, EnableMultiPort: true, PortRangeStart: port + 1, PortRangeEnd: port + 2}, &stubSource{})
	t.Cleanup(svc.Stop)
	require.Error(t, svc.Start(context.Background()))
	h, s := svc.Active()
	require.False(t, h)
	require.False(t, s)
	for p := port; p <= port+1; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		require.NoError(t, err, "partially started port %d was not released", p)
		_ = ln.Close()
	}
	require.NoError(t, busy.Close())
	require.NoError(t, svc.Start(context.Background()), "failed start must remain retryable")
}

func TestMultiPortCancellationReleasesSilentClientsAndPorts(t *testing.T) {
	port := freePortRange(t, 2)
	svc := New(Config{EnableMultiPort: true, PortRangeStart: port, PortRangeEnd: port + 1}, &stubSource{})
	t.Cleanup(svc.Stop)
	for range 2 {
		ctx, cancel := context.WithCancel(context.Background())
		require.NoError(t, svc.Start(ctx))
		silent, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		require.NoError(t, err)
		cancel()
		_ = silent.SetReadDeadline(time.Now().Add(time.Second))
		_, err = silent.Read(make([]byte, 1))
		require.Error(t, err)
		if timeout, ok := err.(net.Error); ok {
			require.False(t, timeout.Timeout())
		}
		_ = silent.Close()
		require.Eventually(t, func() bool { h, s := svc.Active(); return !h && !s }, time.Second, 10*time.Millisecond)
		done := make(chan struct{})
		go func() { svc.Stop(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("Stop blocked")
		}
		for p := port; p <= port+1; p++ {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
			require.NoError(t, err)
			_ = ln.Close()
		}
	}
}
