package entry

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

type racingDialer struct {
	wg         sync.WaitGroup
	slowClosed chan struct{}
	fastCalls  atomic.Int32
	totalCalls atomic.Int32
}

func (d *racingDialer) DialContext(ctx context.Context, _, address string) (net.Conn, error) {
	d.totalCalls.Add(1)
	client, server := net.Pipe()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer server.Close()
		reader := bufio.NewReader(server)
		if _, err := http.ReadRequest(reader); err != nil {
			return
		}
		if strings.HasPrefix(address, "slow:") {
			<-ctx.Done()
			close(d.slowClosed)
			return
		}
		d.fastCalls.Add(1)
		if _, err := io.WriteString(server, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		io.Copy(server, reader)
	}()
	return client, nil
}

func TestHedgedConnectionUsesWinnerAndCancelsLoser(t *testing.T) {
	dial := &racingDialer{slowClosed: make(chan struct{})}
	recorder := newStubRecorder()
	nodes := []model.Proxy{{ID: "slow", Host: "slow", Port: 80, Scheme: "http"}, {ID: "fast", Host: "fast", Port: 80, Scheme: "http"}}
	svc := New(Config{MaxRetries: 1, HandshakeTimeout: time.Second, HedgeDelay: 20 * time.Millisecond}, &stubSource{nodes: nodes}, WithDialer(dial), WithRecorder(recorder))
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		svc.handleConnection(ctx, httpTunnel(server), "target.test:443", "", nil)
		close(done)
	}()
	client.SetDeadline(time.Now().Add(2 * time.Second))
	reader := bufio.NewReader(client)
	start := time.Now()
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
	require.Less(t, time.Since(start), 600*time.Millisecond)
	_, err = io.WriteString(client, "business data\n")
	require.NoError(t, err)
	line, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "business data\n", line)
	live := svc.Connections("")
	require.Len(t, live, 1)
	require.Equal(t, "fast", live[0].NodeID)
	require.Equal(t, 2, live[0].Attempts)
	require.Eventually(t, func() bool {
		rows := svc.Connections("")
		return len(rows) == 1 && rows[0].Upload > 0 && rows[0].Download > 0
	}, time.Second, time.Millisecond)
	select {
	case <-dial.slowClosed:
	case <-time.After(time.Second):
		t.Fatal("losing dial did not close")
	}
	require.True(t, svc.CloseConnection(live[0].ID))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tunnel did not stop")
	}
	dial.wg.Wait()
	require.EqualValues(t, 1, dial.fastCalls.Load())
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	require.Zero(t, recorder.failures["slow"])
	require.Equal(t, 1, recorder.successes["fast"])
	require.Zero(t, svc.ActiveNodeConnections("slow"))
	require.Zero(t, svc.ActiveNodeConnections("fast"))
}

func TestBudgetAllowsHealthyCandidateAfterBlackHole(t *testing.T) {
	dial := &racingDialer{slowClosed: make(chan struct{})}
	svc := New(Config{MaxRetries: 1, HandshakeTimeout: 200 * time.Millisecond}, &stubSource{nodes: []model.Proxy{{ID: "slow", Host: "slow", Port: 80, Scheme: "http"}, {ID: "fast", Host: "fast", Port: 80, Scheme: "http"}}}, WithDialer(dial))
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		svc.handleConnection(ctx, httpTunnel(server), "target.test:443", "", nil)
		close(done)
	}()
	client.SetDeadline(time.Now().Add(time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(client), &http.Request{Method: http.MethodConnect})
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
	client.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tunnel did not stop")
	}
	dial.wg.Wait()
	require.EqualValues(t, 1, dial.fastCalls.Load())
}

func TestHedgingCancellationDoesNotPenalizeNodes(t *testing.T) {
	dial := &deadlineDial{}
	recorder := newStubRecorder()
	svc := New(Config{MaxRetries: 1, HedgeDelay: 10 * time.Millisecond, HandshakeTimeout: time.Second}, &stubSource{nodes: []model.Proxy{{ID: "a", Host: "a", Port: 80, Scheme: "http"}, {ID: "b", Host: "b", Port: 80, Scheme: "http"}}}, WithDialer(dial), WithRecorder(recorder))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.handleConnection(ctx, &fakeConn{}, "target.test:443", "", nil); close(done) }()
	require.Eventually(t, func() bool { return dial.calls.Load() == 2 }, time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("canceled race stuck")
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	require.Empty(t, recorder.failures)
}

func TestFastFirstCandidateDoesNotLaunchHedge(t *testing.T) {
	dial := &racingDialer{slowClosed: make(chan struct{})}
	svc := New(Config{}, &stubSource{}, WithDialer(dial))
	first := model.Proxy{ID: "first", Host: "fast", Port: 80, Scheme: "http"}
	second := first
	second.ID = "second"
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, used := svc.connectRace(ctx, svc.forwarder.(*tcpForwarder), first, second, "target.test:443", 100*time.Millisecond, map[string]struct{}{})
	require.NoError(t, result.err)
	require.Equal(t, 1, used)
	require.EqualValues(t, 1, dial.totalCalls.Load())
	result.conn.Close()
	result.release()
	dial.wg.Wait()
	require.Zero(t, svc.ActiveNodeConnections(first.ID))
}

func TestHedgeCandidatesPreserveStickyExitAndRouteFilters(t *testing.T) {
	first := model.Proxy{ID: "first", Country: "US", EgressIP: "1.1.1.1"}
	same := first
	same.ID = "same-exit"
	other := first
	other.ID = "other-exit"
	other.EgressIP = "8.8.8.8"
	svc := New(Config{}, &stubSource{nodes: []model.Proxy{first, other, same}})
	ctx := context.WithValue(context.Background(), routeKey{}, dynamicRoute{Active: true, Country: "US", Session: "keep"})
	got, ok := svc.hedgeCandidate(ctx, first, "target.test:443", "client", nil)
	require.True(t, ok)
	require.Equal(t, "same-exit", got.ID)
	_, ok = svc.hedgeCandidate(ctx, first, "target.test:443", "client", map[string]struct{}{"same-exit": {}})
	require.False(t, ok)
	ctx = context.WithValue(context.Background(), routeKey{}, dynamicRoute{Active: true, Country: "JP"})
	_, ok = svc.hedgeCandidate(ctx, first, "target.test:443", "client", nil)
	require.False(t, ok)
}
