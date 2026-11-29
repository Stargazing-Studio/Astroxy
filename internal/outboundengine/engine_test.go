package outboundengine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestExternalCoreRealVLESSTunnelsAndLifecycle(t *testing.T) {
	binary := os.Getenv("ASTROXY_TEST_SINGBOX")
	if binary == "" {
		t.Skip("set ASTROXY_TEST_SINGBOX for real core integration")
	}
	binary, err := filepath.Abs(binary)
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	uuid := "11111111-1111-4111-8111-111111111111"
	configuration := map[string]any{"log": map[string]any{"disabled": true}, "inbounds": []any{map[string]any{"type": "vless", "listen": "127.0.0.1", "listen_port": port, "users": []any{map[string]any{"uuid": uuid}}}}, "outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}}, "route": map[string]any{"final": "direct"}}
	raw, _ := json.Marshal(configuration)
	upstream := exec.Command(binary, "run", "-c", "stdin")
	hideWindow(upstream)
	upstream.Stdin = bytes.NewReader(raw)
	var logs bytes.Buffer
	upstream.Stderr = &logs
	require.NoError(t, upstream.Start())
	defer func() { upstream.Process.Kill(); upstream.Wait() }()
	require.Eventually(t, func() bool {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 50*time.Millisecond)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}, 3*time.Second, 20*time.Millisecond)
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); body, _ := io.ReadAll(c); c.Write(append([]byte("reply:"), body...)) }()
		}
	}()
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	p := model.Proxy{ID: "vless", Host: "127.0.0.1", Port: port, Scheme: "vless", Password: uuid}
	engine, err := New(context.Background(), Config{Enabled: true, Path: binary, MaxProcesses: 1, BatchSize: 8}, policy, true, func(context.Context) ([]model.Proxy, error) { return []model.Proxy{p}, nil })
	require.NoError(t, err)
	defer engine.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := engine.Dial(ctx, p, echo.Addr().String())
	require.NoError(t, err)
	defer c.Close()
	require.Len(t, engine.batches, 1)
	_, err = c.Write([]byte("half-close"))
	require.NoError(t, err)
	require.NoError(t, c.(interface{ CloseWrite() error }).CloseWrite())
	body, err := io.ReadAll(c)
	require.NoError(t, err)
	require.Equal(t, "reply:half-close", string(body))
	c.Close()
	second, err := engine.Dial(ctx, p, echo.Addr().String())
	require.NoError(t, err)
	require.Len(t, engine.batches, 1)
	require.Equal(t, 1, engine.batches[0].refs)
	different := p
	different.Password = "22222222-2222-4222-8222-222222222222"
	_, err = engine.Dial(ctx, different, echo.Addr().String())
	require.ErrorContains(t, err, "capacity")
	cancelled, stop := context.WithCancel(ctx)
	stop()
	_, err = engine.Dial(cancelled, p, echo.Addr().String())
	require.ErrorIs(t, err, context.Canceled)
	second.Close()
	require.Zero(t, engine.batches[0].refs)
	t.Run("relay is used and its failure is not bypassed", func(t *testing.T) {
		var calls atomic.Int32
		relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			up, err := net.DialTimeout("tcp", r.Host, time.Second)
			if err != nil {
				http.Error(w, "upstream", 502)
				return
			}
			c, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				up.Close()
				return
			}
			defer c.Close()
			defer up.Close()
			c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			done := make(chan struct{})
			go func() { io.Copy(up, c); up.(*net.TCPConn).CloseWrite(); close(done) }()
			io.Copy(c, up)
			<-done
		}))
		defer relay.Close()
		_, rawPort, _ := net.SplitHostPort(relay.Listener.Addr().String())
		relayPort, _ := strconv.Atoi(rawPort)
		chained := p
		chained.Relays = []model.RelayHop{{Scheme: "http", Host: "127.0.0.1", Port: relayPort}}
		conn, err := engine.Dial(ctx, chained, echo.Addr().String())
		require.NoError(t, err)
		conn.SetDeadline(time.Now().Add(time.Second))
		conn.Write([]byte("chain"))
		require.NoError(t, conn.(interface{ CloseWrite() error }).CloseWrite())
		body, err := io.ReadAll(conn)
		require.NoError(t, err)
		require.Equal(t, "reply:chain", string(body))
		conn.Close()
		require.EqualValues(t, 1, calls.Load())
		relay.Close()
		failed, err := engine.Dial(ctx, chained, echo.Addr().String())
		if failed != nil {
			failed.Close()
		}
		require.Error(t, err)
	})
	done := engine.batches[0].done
	require.NoError(t, engine.Close())
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("core still running")
	}
	_, err = engine.Dial(ctx, p, echo.Addr().String())
	require.Error(t, err)
}
