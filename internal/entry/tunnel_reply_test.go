package entry

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

type rejectedDial struct{ calls atomic.Int32 }

func (d *rejectedDial) DialContext(context.Context, string, string) (net.Conn, error) {
	d.calls.Add(1)
	return nil, errors.New("upstream refused")
}

func TestFailedTunnelNeverRepliesSuccess(t *testing.T) {
	for _, protocol := range []string{"http", "socks"} {
		for _, direct := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/direct=%t", protocol, direct), func(t *testing.T) {
				dial := &rejectedDial{}
				cfg := Config{AllowPrivateTargets: true, MaxRetries: 1}
				svc := New(cfg, &stubSource{nodes: []model.Proxy{{ID: "a", Host: "127.0.0.1", Port: 1, Scheme: "http"}, {ID: "b", Host: "127.0.0.1", Port: 2, Scheme: "http"}}}, WithDialer(dial), WithDirectDialer(dial))
				if direct {
					svc.UpdateRules([]RuleConfig{{Match: "localhost", Action: RuleActionDirect}})
				}
				client, inbound := net.Pipe()
				defer client.Close()
				done := make(chan struct{})
				go func() {
					defer close(done)
					if protocol == "http" {
						svc.serveHTTPConn(context.Background(), inbound)
					} else {
						svc.serveSOCKSConn(context.Background(), inbound)
					}
				}()
				require.NoError(t, client.SetDeadline(time.Now().Add(3*time.Second)))
				if protocol == "http" {
					_, err := fmt.Fprint(client, "CONNECT localhost:443 HTTP/1.1\r\nHost: localhost:443\r\n\r\n")
					require.NoError(t, err)
					line, err := bufio.NewReader(client).ReadString('\n')
					require.NoError(t, err)
					require.Contains(t, line, "502")
				} else {
					_, err := client.Write([]byte{5, 1, 0})
					require.NoError(t, err)
					var method [2]byte
					_, err = io.ReadFull(client, method[:])
					require.NoError(t, err)
					require.Equal(t, byte(0), method[1])
					req := append([]byte{5, 1, 0, 3, 9}, []byte("localhost")...)
					req = append(req, 1, 187)
					_, err = client.Write(req)
					require.NoError(t, err)
					var reply [10]byte
					_, err = io.ReadFull(client, reply[:])
					require.NoError(t, err)
					require.Equal(t, byte(1), reply[1])
				}
				client.Close()
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("handler did not finish")
				}
				if direct {
					require.Equal(t, int32(1), dial.calls.Load())
				} else {
					require.Equal(t, int32(2), dial.calls.Load())
				}
			})
		}
	}
}

func TestHTTPWaitsForUpstreamHandshakeAndKeepsBufferedPayload(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	requested := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		close(requested)
		<-release
		fmt.Fprint(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
		io.Copy(c, br)
	}()
	svc := New(Config{AllowPrivateTargets: true, HandshakeTimeout: 200 * time.Millisecond}, &stubSource{nodes: []model.Proxy{{ID: "a", Scheme: "http"}}}, WithDialer(&dialToAddr{addr: ln.Addr().String()}))
	client, inbound := net.Pipe()
	defer client.Close()
	go svc.serveHTTPConn(context.Background(), inbound)
	_, err = fmt.Fprint(client, "CONNECT localhost:443 HTTP/1.1\r\nHost: localhost:443\r\n\r\nhello")
	require.NoError(t, err)
	<-requested
	client.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	var first [1]byte
	_, err = client.Read(first[:])
	require.Error(t, err)
	var timeout net.Error
	require.ErrorAs(t, err, &timeout)
	require.True(t, timeout.Timeout())
	close(release)
	client.SetDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(client)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "200")
	for {
		line, err = br.ReadString('\n')
		require.NoError(t, err)
		if line == "\r\n" {
			break
		}
	}
	var payload [5]byte
	_, err = io.ReadFull(br, payload[:])
	require.NoError(t, err)
	require.Equal(t, "hello", string(payload[:]))
	time.Sleep(220 * time.Millisecond)
	_, err = client.Write([]byte("later"))
	require.NoError(t, err)
	_, err = io.ReadFull(br, payload[:])
	require.NoError(t, err)
	require.Equal(t, "later", string(payload[:]))
	client.Close()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("upstream did not close")
	}
}
