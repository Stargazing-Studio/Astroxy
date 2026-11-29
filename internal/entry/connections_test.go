package entry

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"io"
	"net"
	"testing"
	"time"
)

type controlledDirectDialer struct{ target net.Conn }

func (d controlledDirectDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return d.target, nil
}

func TestKillActiveDirectConnectionSettlesTrafficWithoutHealthPenalty(t *testing.T) {
	up, target := net.Pipe()
	defer target.Close()
	s := New(Config{AllowPrivateTargets: true, APIKeys: []APIKey{{ID: "id", Name: "client", Key: "key"}}, Rules: []RuleConfig{{Match: "direct.example", Action: "direct"}}}, nil, WithDirectDialer(controlledDirectDialer{up}))
	server, client := net.Pipe()
	defer client.Close()
	ctx, finish := s.beginConnection(context.Background(), server)
	done := make(chan struct{})
	go func() { s.serveHTTPConn(ctx, server); finish(); close(done) }()
	go func() {
		_, _ = fmt.Fprintf(client, "CONNECT direct.example:443 HTTP/1.1\r\nHost: direct.example:443\r\nProxy-Authorization: Basic %s\r\n\r\n", base64.StdEncoding.EncodeToString([]byte("astroxy:key")))
	}()
	r := bufio.NewReader(client)
	line, err := r.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "200")
	for {
		line, err = r.ReadString('\n')
		require.NoError(t, err)
		if line == "\r\n" {
			break
		}
	}
	go func() { _, _ = client.Write([]byte("payload")) }()
	buf := make([]byte, 7)
	_, err = io.ReadFull(target, buf)
	require.NoError(t, err)
	require.Eventually(t, func() bool { rows := s.Connections(""); return len(rows) == 1 && rows[0].Upload == 7 }, time.Second, 10*time.Millisecond)
	rows := s.Connections("")
	require.Equal(t, "direct", rows[0].Action)
	require.True(t, s.CloseConnection(rows[0].ID))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("kill did not close direct tunnel")
	}
	require.Empty(t, s.clients.active)
}

func TestLiveConnectionCancelAndAccounting(t *testing.T) {
	logs := logbuf.New(20)
	s := New(Config{APIKeys: []APIKey{{ID: "stable", Name: "client", Key: "test"}}, Rules: []RuleConfig{{Match: "*.example", Action: "proxy"}}}, nil, WithConnectionLogs(logs))
	server, client := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx, finish := s.beginConnection(context.Background(), server)
	s.identifyConnection(ctx, "client", "api.example:443")
	n := model.Proxy{ID: "node", Name: "Node", EgressIP: "192.0.2.1"}
	liveAttempt(ctx, n)
	liveEstablished(ctx, n)
	liveTraffic(ctx, 123, 456)
	rows := s.Connections("api.example")
	require.Len(t, rows, 1)
	require.Equal(t, "stable", rows[0].ClientID)
	require.Equal(t, "*.example", rows[0].Rule)
	require.Equal(t, uint64(123), rows[0].Upload)
	require.True(t, s.CloseConnection(rows[0].ID))
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.True(t, s.CloseConnection(rows[0].ID))
	finish()
	require.Empty(t, s.Connections(""))
	require.False(t, s.CloseConnection(rows[0].ID))
	require.Equal(t, "closed", logs.List(10, "", "")[0].Stage)
}

func TestLiveConnectionKillCancelsHandshakeAndDoesNotTouchLaterConnection(t *testing.T) {
	s := New(Config{HTTPPort: 0, SOCKSPort: 0}, nil)
	a, b := net.Pipe()
	defer b.Close()
	ctx, finish := s.beginConnection(context.Background(), a)
	done := make(chan struct{})
	go func() { s.serveHTTPConn(ctx, a); finish(); close(done) }()
	rows := s.Connections("")
	require.Len(t, rows, 1)
	require.True(t, s.CloseConnection(rows[0].ID))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handshake still blocked")
	}
	c, d := net.Pipe()
	defer c.Close()
	defer d.Close()
	next, release := s.beginConnection(context.Background(), c)
	defer release()
	require.False(t, s.CloseConnection(rows[0].ID))
	require.NoError(t, next.Err())
}
