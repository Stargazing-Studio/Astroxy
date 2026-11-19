package entry

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTargetResolutionReplies(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ips        []net.IP
		err        error
		httpStatus int
		socksCode  byte
	}{
		{"not_found", nil, &net.DNSError{Err: "no such host", IsNotFound: true}, 502, 4},
		{"timeout", nil, &net.DNSError{Err: "timeout", IsTimeout: true}, 504, 4},
		{"no_addresses", nil, nil, 502, 4},
		{"private", []net.IP{net.ParseIP("10.0.0.1")}, nil, 403, 2},
		{"mixed", []net.IP{net.ParseIP("1.1.1.1"), net.ParseIP("10.0.0.1")}, nil, 403, 2},
	} {
		for _, protocol := range []string{"http", "socks"} {
			t.Run(tc.name+"/"+protocol, func(t *testing.T) {
				resolver := &stubResolver{ips: tc.ips, err: tc.err}
				svc, fw, rec := resolutionTestService(t)
				svc.filter.resolveHost = resolver.resolve
				status := targetResolutionReply(t, svc, protocol)
				if protocol == "http" {
					assert.Equal(t, tc.httpStatus, status)
				} else {
					assert.Equal(t, int(tc.socksCode), status)
				}
				assert.Zero(t, fw.Calls(), "failed target validation must not contact a proxy")
				assert.Zero(t, rec.Failures("node"), "local DNS failure must not penalize a proxy")
			})
		}
	}
}

func TestTargetResolutionHasDeadline(t *testing.T) {
	for _, protocol := range []string{"http", "socks", "direct"} {
		t.Run(protocol, func(t *testing.T) {
			svc, fw, _ := resolutionTestService(t)
			remaining := make(chan time.Duration, 1)
			svc.filter.resolveHost = func(ctx context.Context, _ string) ([]net.IP, error) {
				deadline, ok := ctx.Deadline()
				if ok {
					remaining <- time.Until(deadline)
				} else {
					remaining <- time.Hour
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if protocol == "direct" {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				dial := &deadlineDial{}
				svc.directDialer = dial
				svc.handleConnectionDirect(ctx, &fakeConn{}, "target.test:443")
				assert.Zero(t, dial.calls.Load())
			} else {
				status := targetResolutionReply(t, svc, protocol)
				if protocol == "http" {
					assert.Equal(t, 504, status)
				} else {
					assert.Equal(t, 4, status)
				}
			}
			assert.LessOrEqual(t, <-remaining, 100*time.Millisecond, "DNS must receive the configured timeout")
			assert.Zero(t, fw.Calls())
		})
	}
}

func resolutionTestService(t *testing.T) (*Service, *stubForwarder, *stubRecorder) {
	t.Helper()
	fw, rec := &stubForwarder{}, newStubRecorder()
	svc := newTestService(t, Config{HandshakeTimeout: 100 * time.Millisecond},
		&stubSource{nodes: []model.Proxy{{ID: "node", Scheme: model.SchemeHTTP}}}, fw, rec, &stubBlacklister{})
	return svc, fw, rec
}

func targetResolutionReply(t *testing.T, svc *Service, protocol string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	client, server := net.Pipe()
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		client.Close()
		server.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("entry handler did not stop")
		}
	})
	require.NoError(t, client.SetDeadline(time.Now().Add(2*time.Second)))
	go func() {
		defer close(done)
		if protocol == "http" {
			svc.serveHTTPConn(ctx, server)
		} else {
			svc.serveSOCKSConn(ctx, server)
		}
	}()
	if protocol == "http" {
		_, err := fmt.Fprint(client, "CONNECT target.test:443 HTTP/1.1\r\nHost: target.test:443\r\n\r\n")
		require.NoError(t, err)
		response, err := http.ReadResponse(bufio.NewReader(client), &http.Request{Method: http.MethodConnect})
		require.NoError(t, err)
		response.Body.Close()
		return response.StatusCode
	}
	_, err := client.Write([]byte{5, 1, 0})
	require.NoError(t, err)
	greeting := make([]byte, 2)
	_, err = io.ReadFull(client, greeting)
	require.NoError(t, err)
	require.Equal(t, []byte{5, 0}, greeting)
	request := append([]byte{5, 1, 0, 3, byte(len("target.test"))}, []byte("target.test")...)
	_, err = client.Write(append(request, 1, 187))
	require.NoError(t, err)
	reply := make([]byte, 10)
	_, err = io.ReadFull(client, reply)
	require.NoError(t, err)
	return int(reply[1])
}
