package entry

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// --- H1: exhaustion reply content -------------------------------------------

// TestServeHTTPConnExhaustionReply verifies that when the pool is empty an HTTP
// CONNECT gets an explicit 503 reply (NOT a 200 Connection Established followed
// by a drop). The preflight in serveHTTPConn writes the 503 before any success
// ack, so the client never sees a half-up tunnel. AllowPrivateTargets is set so
// the SSRF filter doesn't short-circuit on the example.com target (which would
// surface a 403 before the pool preflight runs).
func TestServeHTTPConnExhaustionReply(t *testing.T) {
	src := &stubSource{nodes: nil} // empty pool -> exhausted
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{HTTPPort: pickPort(t), Strategy: StrategyRoundRobin, AllowPrivateTargets: true}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.HTTPPort))
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(line, "HTTP/1.1 503"), "expected 503, got %q", line)
	// And NOT a success ack.
	assert.NotContains(t, line, "200 Connection Established")
	// The forwarder must never have been dialed.
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// TestServeSOCKSConnExhaustionReply verifies that when the pool is empty a
// SOCKS5 CONNECT gets a 0x01 (general failure) reply, NOT a 0x00 success frame
// followed by a drop. The success reply is deferred until after the pool
// preflight passes, so an empty pool surfaces as the failure reply on the wire.
// AllowPrivateTargets is set so the SSRF filter doesn't short-circuit on
// example.com (which would surface 0x02 instead of 0x01).
func TestServeSOCKSConnExhaustionReply(t *testing.T) {
	src := &stubSource{nodes: nil} // empty pool -> exhausted
	fw := &stubForwarder{}
	rec := newStubRecorder()
	cfg := Config{SOCKSPort: pickPort(t), Strategy: StrategyRoundRobin, AllowPrivateTargets: true}
	svc := newTestService(t, cfg, src, fw, rec, &stubBlacklister{})
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoaE(svc.cfg.SOCKSPort))
	require.NoError(t, err)
	defer conn.Close()
	// Greeting: no-auth.
	_, _ = conn.Write([]byte{0x05, 0x01, 0x00})
	method := make([]byte, 2)
	_, err = io.ReadFull(conn, method)
	require.NoError(t, err)
	require.Equal(t, byte(0x05), method[0])
	require.Equal(t, byte(0x00), method[1], "no-auth selected")
	// CONNECT example.com:443 (domain).
	host := "example.com"
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, host...)
	req = append(req, byte(443>>8), byte(443&0xff))
	_, err = conn.Write(req)
	require.NoError(t, err)
	rep := make([]byte, 4)
	_, err = io.ReadFull(conn, rep)
	require.NoError(t, err)
	// REP (field 1) must be 0x01 (general failure), NOT 0x00 (success).
	assert.Equal(t, byte(0x01), rep[1], "expected SOCKS5 0x01 exhaustion reply, got 0x%02x", rep[1])
	// The forwarder must never have been dialed.
	require.Eventually(t, func() bool { return fw.Calls() == 0 }, 1*time.Second, 5*time.Millisecond)
}

// --- M2: MaxRetries rotation + same-node retry ---------------------------------

// callCountingForwarder is a stubForwarder that fails the first N calls to a
// node and succeeds thereafter. It records the per-node call order so tests can
// assert which node was tried when.
type callCountingForwarder struct {
	stubForwarder
	mu        sync.Mutex
	failFirst map[string]int // node id -> number of leading failures to inject
	calls     map[string]int // node id -> total calls
	order     []string       // node IDs in call order
}

func newCallCountingForwarder(failFirst map[string]int) *callCountingForwarder {
	return &callCountingForwarder{
		stubForwarder: stubForwarder{up: 7, down: 9},
		failFirst:     failFirst,
		calls:         map[string]int{},
	}
}

func (f *callCountingForwarder) Forward(ctx context.Context, c net.Conn, node model.Proxy, target string) (uint64, uint64, error) {
	f.mu.Lock()
	f.calls[node.ID]++
	f.order = append(f.order, node.ID)
	n := f.calls[node.ID]
	lead := f.failFirst[node.ID]
	f.mu.Unlock()
	if n <= lead {
		return 0, 0, errors.New("node refused")
	}
	return f.stubForwarder.Forward(ctx, c, node, target)
}

// orderSnapshot returns a copy of the call-order slice under the mutex.
func (f *callCountingForwarder) orderSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.order))
	copy(out, f.order)
	return out
}

// callsFor returns the total call count for a node id.
func (f *callCountingForwarder) callsFor(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[id]
}

// TestHandleConnectionMultiNodeRetryRotation verifies the retry loop rotates
// across distinct nodes when earlier ones fail, and that the abandoned nodes
// get RecordFailure (M1 + M2). With MaxRetries=2 and a round-robin selector
// whose index advances across calls, the three attempts walk:
//
//	attempt 0: Select[a,b,c] idx0 -> a (fail),   idx -> 1
//	attempt 1: Select[b,c]     idx1 -> c (fail), idx -> 2   (a filtered out)
//	attempt 2: Select[b]        idx2 -> b (ok),   idx -> 3   (a,c filtered out)
//
// so the call order is [a, c, b] — three distinct nodes, not a re-tried a. a
// and c each get a RecordFailure on rotation; b carries the success. Before M2
// the loop broke immediately because next.ID == node.ID was always true on a
// single candidate; before M1 the abandoned nodes kept a zero streak because
// RecordFailure only ran on the final-failure path.
func TestHandleConnectionMultiNodeRetryRotation(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{
		{ID: "a", Scheme: model.SchemeHTTP},
		{ID: "b", Scheme: model.SchemeHTTP},
		{ID: "c", Scheme: model.SchemeHTTP},
	}}
	// a and c each fail their first call; b succeeds immediately. (a is tried
	// first and fails; c is the selector's second pick and fails; b is the last
	// candidate standing and succeeds.)
	fw := newCallCountingForwarder(map[string]int{"a": 1, "c": 1})
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, MaxRetries: 2}
	// *callCountingForwarder satisfies the Forwarder interface via embedding +
	// override, but newTestService takes a concrete *stubForwarder, so wire it
	// through New + WithForwarder (which accepts the interface) instead.
	svc := New(cfg, src, WithForwarder(fw), WithRecorder(rec), WithBlacklister(bl))

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)

	// b (the last candidate) should be the one that succeeded.
	assert.Equal(t, 1, rec.Successes("b"), "last node succeeded")
	assert.Equal(t, [2]uint64{7, 9}, rec.Traffic("b"))
	// a and c were tried, failed, and abandoned mid-rotation (M1).
	assert.Equal(t, 1, rec.Failures("a"), "abandoned node a got a failure")
	assert.Equal(t, 1, rec.Failures("c"), "abandoned node c got a failure")
	// b was never abandoned (it succeeded), so it has no failure recorded.
	assert.Equal(t, 0, rec.Failures("b"))
	// No blacklist: AutoBlacklist defaults off and the streak is 1 per node.
	assert.Empty(t, bl.hits)
	// Call order: a, c, b — three distinct nodes, not a re-tried a (M2).
	assert.Equal(t, []string{"a", "c", "b"}, fw.orderSnapshot())
}

// TestHandleConnectionSingleNodeRetry verifies a single-node pool retries the
// SAME node up to MaxRetries+1 attempts instead of breaking immediately. With
// MaxRetries=2 the forwarder is called up to 3 times; here it fails twice then
// succeeds on the third. Before M2 the loop broke because next.ID == node.ID
// was always true.
func TestHandleConnectionSingleNodeRetry(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "solo", Scheme: model.SchemeHTTP}}}
	// solo fails its first 2 calls, succeeds on the 3rd.
	fw := newCallCountingForwarder(map[string]int{"solo": 2})
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, MaxRetries: 2}
	svc := New(cfg, src, WithForwarder(fw), WithRecorder(rec), WithBlacklister(bl))

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)

	// Three calls, all on the same node.
	assert.Equal(t, 3, fw.callsFor("solo"), "single node retried up to 3 times")
	assert.Equal(t, []string{"solo", "solo", "solo"}, fw.orderSnapshot())
	// It eventually succeeded.
	assert.Equal(t, 1, rec.Successes("solo"))
	assert.Equal(t, 2, rec.Failures("solo"), "both failed attempts are recorded")
	assert.Empty(t, bl.hits)
}

// TestHandleConnectionSingleNodeExhaustsRetry counts every failed attempt.
func TestHandleConnectionSingleNodeExhaustsRetry(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "solo", Scheme: model.SchemeHTTP}}}
	// solo fails every call.
	fw := &stubForwarder{err: errors.New("refused")}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, MaxRetries: 2, AutoBlacklist: true, UnhealthyThreshold: 5}
	svc := newTestService(t, cfg, src, fw, rec, bl)

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)

	// Exactly MaxRetries+1 = 3 calls, all on the same node.
	assert.Equal(t, 3, fw.calls, "single node retried up to MaxRetries+1 times")
	assert.Equal(t, 3, rec.Failures("solo"), "each failed attempt is recorded")
	assert.Empty(t, bl.hits, "streak 3 < threshold 5, no blacklist")
}

// --- M1: abandoned-node RecordFailure on rotation ----------------------------

// TestHandleConnectionAbandonedNodeRecordFailure verifies that when the retry
// loop rotates from a failed node to a healthy one, the abandoned node gets a
// RecordFailure BEFORE the active marker moves off it (M1). MaxRetries=1, pool
// [a,b]: a fails once then b succeeds. a's fail streak must be 1 even though
// the connection overall succeeded.
func TestHandleConnectionAbandonedNodeRecordFailure(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{
		{ID: "a", Scheme: model.SchemeHTTP},
		{ID: "b", Scheme: model.SchemeHTTP},
	}}
	// a fails once; b succeeds immediately.
	fw := newCallCountingForwarder(map[string]int{"a": 1})
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, MaxRetries: 1}
	svc := New(cfg, src, WithForwarder(fw), WithRecorder(rec), WithBlacklister(bl))

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)

	// b succeeded and carries the traffic.
	assert.Equal(t, 1, rec.Successes("b"))
	assert.Equal(t, [2]uint64{7, 9}, rec.Traffic("b"))
	// a was abandoned mid-rotation and got its failure recorded (M1). Without
	// the fix, a's streak stayed 0 because RecordFailure only ran on the
	// final-failure path (which never fired — the connection succeeded).
	assert.Equal(t, 1, rec.Failures("a"), "abandoned node a got RecordFailure on rotation")
	// No blacklist: AutoBlacklist off and streak is 1.
	assert.Empty(t, bl.hits)
}

func TestPipeIdleTimeoutFires(t *testing.T) {
	a, client := net.Pipe()
	b, remote := net.Pipe()
	defer a.Close()
	defer b.Close()
	defer client.Close()
	defer remote.Close()
	done := make(chan struct{})
	var up, down uint64
	var err error
	go func() { up, down, err = pipe(a, b, 100*time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pipe did not return within idle window")
	}
	require.NoError(t, err)
	require.Zero(t, up)
	require.Zero(t, down)
}
