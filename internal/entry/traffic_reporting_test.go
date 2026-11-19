package entry

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestDefaultForwarderReportsTrafficBeforeTunnelCloses(t *testing.T) {
	client, inbound := net.Pipe()
	upstream, target := net.Pipe()
	t.Cleanup(func() { client.Close(); inbound.Close(); upstream.Close(); target.Close() })
	m := metrics.New(0)
	node := model.Proxy{ID: "node", Scheme: model.SchemeHTTP}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		reader := bufio.NewReader(target)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		_, _ = target.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		_, _ = io.Copy(io.Discard, reader)
	}()
	s := New(Config{IdleTimeout: 5 * time.Second}, &stubSource{}, WithRecorder(m), WithForwarder(&tcpForwarder{dialer: trafficTestDialer{upstream}}))
	done := make(chan struct{})
	go func() {
		s.forwardConnection(ctx, inbound, node, "example.com:443", "test")
		close(done)
	}()
	_, err := client.Write([]byte("live tunnel data"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return m.Snapshot("node").Upload == 16 }, time.Second, time.Millisecond)
	require.EqualValues(t, 1, m.Snapshot("node").SuccessCount, "establishment is reported while the tunnel remains open")
	_, err = client.Write([]byte("tail"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return m.Snapshot("node").Upload == 20 }, time.Second, time.Millisecond)
	select {
	case <-done:
		t.Fatal("tunnel ended before the traffic was observed")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tunnel failed to stop")
	}
	assert.EqualValues(t, 20, m.Snapshot("node").Upload)
	assert.EqualValues(t, 1, m.Snapshot("node").SuccessCount)
}

type trafficTestDialer struct{ conn net.Conn }

func (d trafficTestDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return d.conn, nil
}
