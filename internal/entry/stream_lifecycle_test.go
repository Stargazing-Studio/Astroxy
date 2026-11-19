package entry

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func tcpPair(t *testing.T) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer ln.Close()
	client, err := net.DialTCP("tcp", nil, ln.Addr().(*net.TCPAddr))
	require.NoError(t, err)
	server, err := ln.AcceptTCP()
	require.NoError(t, err)
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

func TestEntryPreservesHalfCloseAndReverseResponse(t *testing.T) {
	for _, protocol := range []string{"http", "socks"} {
		for _, direct := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/direct=%t", protocol, direct), func(t *testing.T) {
				client, inbound := tcpPair(t)
				upstream, remote := tcpPair(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				remoteDone := make(chan error, 1)
				go func() {
					reader := bufio.NewReader(remote)
					if !direct {
						if _, _, err := readCONNECTRequest(reader); err != nil {
							remoteDone <- err
							return
						}
						if _, err := io.WriteString(remote, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
							remoteDone <- err
							return
						}
					}
					_, err := io.WriteString(remote, "server-finished")
					if err == nil {
						err = remote.CloseWrite()
					}
					if err != nil {
						remoteDone <- err
						return
					}
					reply, err := io.ReadAll(reader)
					if err == nil && string(reply) != "client-receipt" {
						err = fmt.Errorf("wrong reverse payload %q", reply)
					}
					remoteDone <- err
				}()
				svc := New(Config{AllowPrivateTargets: true, IdleTimeout: 5 * time.Second}, &stubSource{nodes: []model.Proxy{{ID: "one", Scheme: "http"}}}, WithDialer(trafficTestDialer{upstream}), WithDirectDialer(trafficTestDialer{upstream}))
				if direct {
					svc.UpdateRules([]RuleConfig{{Match: "localhost", Action: RuleActionDirect}})
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					wrapped := &connWrapper{Conn: inbound, done: make(chan struct{})}
					if protocol == "http" {
						svc.serveHTTPConn(ctx, wrapped)
					} else {
						svc.serveSOCKSConn(ctx, wrapped)
					}
				}()
				t.Cleanup(func() {
					cancel()
					client.Close()
					remote.Close()
					select {
					case <-done:
					case <-time.After(time.Second):
						t.Error("entry did not stop")
					}
				})
				require.NoError(t, client.SetDeadline(time.Now().Add(time.Second)))
				reader := bufio.NewReader(client)
				if protocol == "http" {
					_, err := io.WriteString(client, "CONNECT localhost:443 HTTP/1.1\r\nHost: localhost:443\r\n\r\n")
					require.NoError(t, err)
					line, err := reader.ReadString('\n')
					require.NoError(t, err)
					require.Contains(t, line, "200")
					line, err = reader.ReadString('\n')
					require.NoError(t, err)
					require.Equal(t, "\r\n", line)
				} else {
					_, err := client.Write([]byte{5, 1, 0})
					require.NoError(t, err)
					var method [2]byte
					_, err = io.ReadFull(reader, method[:])
					require.NoError(t, err)
					require.Equal(t, byte(0), method[1])
					request := append([]byte{5, 1, 0, 3, 9}, []byte("localhost")...)
					request = append(request, 1, 187)
					_, err = client.Write(request)
					require.NoError(t, err)
					var reply [10]byte
					_, err = io.ReadFull(reader, reply[:])
					require.NoError(t, err)
					require.Equal(t, byte(0), reply[1])
				}
				body, err := io.ReadAll(reader)
				require.NoError(t, err, "upstream FIN must reach the client without closing its upload side")
				require.Equal(t, "server-finished", string(body))
				_, err = io.WriteString(client, "client-receipt")
				require.NoError(t, err)
				require.NoError(t, client.CloseWrite())
				select {
				case err := <-remoteDone:
					require.NoError(t, err)
				case <-time.After(time.Second):
					t.Fatal("reverse response lost")
				}
			})
		}
	}
}

type failedWriter struct {
	net.Conn
	err error
}

func (c failedWriter) Write([]byte) (int, error) { return 0, c.err }

func TestPipeFailureReleasesSilentPeer(t *testing.T) {
	a, client := net.Pipe()
	b, remote := net.Pipe()
	defer a.Close()
	defer b.Close()
	defer client.Close()
	defer remote.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failure := errors.New("destination write failed")
	done := make(chan error, 1)
	go func() { _, _, err := pipeContext(ctx, a, failedWriter{b, failure}, time.Minute); done <- err }()
	_, err := client.Write([]byte("request"))
	require.NoError(t, err)
	select {
	case err := <-done:
		require.ErrorIs(t, err, failure)
	case <-time.After(time.Second):
		t.Fatal("failed pipe retained silent peer")
	}
}

func TestOneWayTrafficKeepsBothDirectionsOpen(t *testing.T) {
	client, a := tcpPair(t)
	b, remote := tcpPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := pipeContext(ctx, a, b, 200*time.Millisecond); done <- err }()
	require.NoError(t, client.SetDeadline(time.Now().Add(3*time.Second)))
	require.NoError(t, remote.SetDeadline(time.Now().Add(3*time.Second)))
	for i := 0; i < 8; i++ {
		_, err := remote.Write([]byte("x"))
		require.NoError(t, err)
		var bytebuf [1]byte
		_, err = io.ReadFull(client, bytebuf[:])
		require.NoError(t, err)
		time.Sleep(40 * time.Millisecond)
	}
	_, err := client.Write([]byte("ack"))
	require.NoError(t, err)
	var ack [3]byte
	_, err = io.ReadFull(remote, ack[:])
	require.NoError(t, err, "active downloads must retain the upload side")
	require.Equal(t, "ack", string(ack[:]))
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("cancel did not release tunnel")
	}
}
