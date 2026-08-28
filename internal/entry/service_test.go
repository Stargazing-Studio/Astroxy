package entry

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
)

// stubSource returns a fixed set of healthy nodes. It also implements NodeByID
// so the rule engine can resolve a rule's Target to a specific node (used by
// the "proxy" action with a pinned target).
type stubSource struct {
	mu    sync.Mutex
	nodes []model.Proxy
	err   error
	byID  map[string]model.Proxy // optional: when set, NodeByID returns the entry
	idErr error                  // when non-nil, NodeByID returns this error
}

func (s *stubSource) HealthyNodes(_ context.Context) ([]model.Proxy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return append([]model.Proxy(nil), s.nodes...), nil
}

func (s *stubSource) NodeByID(_ context.Context, id string) (model.Proxy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idErr != nil {
		return model.Proxy{}, s.idErr
	}
	if p, ok := s.byID[id]; ok {
		return p, nil
	}
	return model.Proxy{}, ErrNoHealthy
}

// stubForwarder returns canned up/down/err per node id.
type stubForwarder struct {
	mu     sync.Mutex
	calls  int
	up     uint64
	down   uint64
	err    error
	errFor map[string]error // node id -> err overrides the global err
}

func (f *stubForwarder) Forward(_ context.Context, _ net.Conn, node model.Proxy, _ string) (uint64, uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if e, ok := f.errFor[node.ID]; ok {
		return 0, 0, e
	}
	return f.up, f.down, f.err
}

// Calls returns the number of Forward invocations. Safe for polling from a
// test goroutine (e.g. inside require.Eventually) — reads the mutex so it
// doesn't race the writer like a bare field read would.
func (f *stubForwarder) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// stubRecorder records every call for assertions.
type stubRecorder struct {
	mu         sync.Mutex
	traffic    map[string][2]uint64
	successes  map[string]int
	failures   map[string]int
	streaks    map[string]int64
	actives    map[string]int
	blacklists map[string]bool
}

func newStubRecorder() *stubRecorder {
	return &stubRecorder{
		traffic:    map[string][2]uint64{},
		successes:  map[string]int{},
		failures:   map[string]int{},
		streaks:    map[string]int64{},
		actives:    map[string]int{},
		blacklists: map[string]bool{},
	}
}

func (r *stubRecorder) RecordTraffic(id string, up, down uint64) {
	r.mu.Lock()
	r.traffic[id] = [2]uint64{r.traffic[id][0] + up, r.traffic[id][1] + down}
	r.mu.Unlock()
}
func (r *stubRecorder) RecordSuccess(id string) {
	r.mu.Lock()
	r.successes[id]++
	r.streaks[id] = 0
	r.mu.Unlock()
}
func (r *stubRecorder) RecordFailure(id string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures[id]++
	r.streaks[id]++
	return r.streaks[id]
}
func (r *stubRecorder) ResetFailStreak(id string) {
	r.mu.Lock()
	r.streaks[id] = 0
	r.mu.Unlock()
}
func (r *stubRecorder) IncActive(id string) {
	r.mu.Lock()
	r.actives[id]++
	r.mu.Unlock()
}
func (r *stubRecorder) DecActive(id string) {
	r.mu.Lock()
	r.actives[id]--
	r.mu.Unlock()
}
func (r *stubRecorder) Active(id string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return int64(r.actives[id])
}

// Snapshot accessors read the recorder's maps under the mutex. The service
// updates these maps from connection-handling goroutines, so a test that polls
// them (e.g. inside require.Eventually) must go through these rather than read
// the map directly — otherwise it races the writer and trips -race.
func (r *stubRecorder) Successes(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.successes[id]
}
func (r *stubRecorder) Failures(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failures[id]
}
func (r *stubRecorder) Actives(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.actives[id]
}
func (r *stubRecorder) Traffic(id string) [2]uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.traffic[id]
}
func (r *stubRecorder) TrafficLen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.traffic)
}

// stubBlacklister records blacklists.
type stubBlacklister struct {
	mu   sync.Mutex
	hits map[string]string
	// unbl tracks Unblacklist calls per node id (count of clears).
	unbl map[string]int
}

func (b *stubBlacklister) Blacklist(id, reason string) error {
	b.mu.Lock()
	if b.hits == nil {
		b.hits = map[string]string{}
	}
	b.hits[id] = reason
	b.mu.Unlock()
	return nil
}

// Unblacklist mirrors the idempotent contract of storeBlacklister.Unblacklist:
// it records the call so tests can assert the entry success path lifted a
// blacklisted marker. A node that was never blacklisted still records the
// call (the stub does not consult hits) — tests assert on unbl count.
func (b *stubBlacklister) Unblacklist(id string) error {
	b.mu.Lock()
	if b.unbl == nil {
		b.unbl = map[string]int{}
	}
	b.unbl[id]++
	b.mu.Unlock()
	return nil
}

// Unblacklists returns the number of Unblacklist calls recorded for id.
func (b *stubBlacklister) Unblacklists(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.unbl[id]
}

// fakeConn is a minimal net.Conn for handleConnection tests.
type fakeConn struct{}

func (*fakeConn) Read([]byte) (int, error)         { return 0, nil }
func (*fakeConn) Write([]byte) (int, error)        { return 0, nil }
func (*fakeConn) Close() error                     { return nil }
func (*fakeConn) LocalAddr() net.Addr              { return nil }
func (*fakeConn) RemoteAddr() net.Addr             { return nil }
func (*fakeConn) SetDeadline(time.Time) error      { return nil }
func (*fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (*fakeConn) SetWriteDeadline(time.Time) error { return nil }

// --- Selector tests --------------------------------------------------------

// TestRoundRobin cycles through the candidates in order.
func TestRoundRobin(t *testing.T) {
	s := NewSelector(StrategyRoundRobin)
	nodes := []model.Proxy{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	for i := 0; i < 6; i++ {
		n, ok := s.Select(nodes)
		require.True(t, ok)
		assert.Equal(t, nodes[i%3].ID, n.ID)
	}
}

// TestRandomAlwaysPicksFromSet verifies the random selector stays in set.
func TestRandomAlwaysPicksFromSet(t *testing.T) {
	s := NewSelector(StrategyRandom)
	nodes := []model.Proxy{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		n, ok := s.Select(nodes)
		require.True(t, ok)
		seen[n.ID] = true
	}
	// With 100 picks on 3 nodes, all three should appear with overwhelming
	// probability.
	assert.Len(t, seen, 3)
}

// TestLeastLatency verifies the lowest-latency node wins.
func TestLeastLatency(t *testing.T) {
	s := NewSelector(StrategyLeastLatency)
	nodes := []model.Proxy{{ID: "a", LatencyMs: 300}, {ID: "b", LatencyMs: 100}, {ID: "c", LatencyMs: 200}}
	n, ok := s.Select(nodes)
	require.True(t, ok)
	assert.Equal(t, "b", n.ID)
}

// TestLeastConnections verifies the fewest-active-connections node wins.
func TestLeastConnections(t *testing.T) {
	s := NewSelector(StrategyLeastConnections)
	nodes := []model.Proxy{{ID: "a", ActiveConnections: 5}, {ID: "b", ActiveConnections: 1}, {ID: "c", ActiveConnections: 3}}
	n, ok := s.Select(nodes)
	require.True(t, ok)
	assert.Equal(t, "b", n.ID)
}

// TestWeightedStaysInSet verifies the weighted selector returns a valid node.
func TestWeightedStaysInSet(t *testing.T) {
	s := NewSelector(StrategyWeighted)
	nodes := []model.Proxy{{ID: "a", LatencyMs: 100}, {ID: "b", LatencyMs: 1000}}
	for i := 0; i < 50; i++ {
		n, ok := s.Select(nodes)
		require.True(t, ok)
		assert.Contains(t, []string{"a", "b"}, n.ID)
	}
}

// TestSelectorEmpty verifies an empty candidate set returns false.
func TestSelectorEmpty(t *testing.T) {
	for _, name := range []string{StrategyRoundRobin, StrategyRandom, StrategyLeastLatency, StrategyLeastConnections, StrategyWeighted, "unknown"} {
		s := NewSelector(name)
		_, ok := s.Select(nil)
		assert.False(t, ok, name)
	}
}

// --- handleConnection tests ------------------------------------------------

// newTestService builds a Service with stubs.
func newTestService(t *testing.T, cfg Config, src *stubSource, fw *stubForwarder, rec *stubRecorder, bl *stubBlacklister) *Service {
	t.Helper()
	return New(cfg, src,
		WithForwarder(fw),
		WithRecorder(rec),
		WithBlacklister(bl),
	)
}

// TestHandleConnectionSuccess verifies traffic + success counters update.
func TestHandleConnectionSuccess(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{up: 100, down: 200}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	svc := newTestService(t, Config{Strategy: StrategyRoundRobin}, src, fw, rec, bl)

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)
	assert.Equal(t, [2]uint64{100, 200}, rec.Traffic("n1"))
	assert.Equal(t, 1, rec.Successes("n1"))
	assert.Equal(t, 0, rec.Failures("n1"))
	assert.Equal(t, 0, rec.Actives("n1"), "active returned to zero after handler")
	assert.Empty(t, bl.hits)
	// §13 auto-recover: a successful forward clears any blacklisted marker via
	// Unblacklist (idempotent — a non-blacklisted node is a no-op at the store
	// layer, but the entry success path still calls it unconditionally).
	assert.Equal(t, 1, bl.Unblacklists("n1"), "success path must call Unblacklist")
}

// TestHandleConnectionSuccessUnblacklistsBlacklistedNode verifies §13: when
// a node is currently blacklisted and a forward then succeeds, the entry
// success path calls Unblacklist to lift the marker so the node can be
// re-deriven as healthy (the stub records the call; the store-level
// idempotency is covered by cmd/astroxy storeBlacklister tests).
func TestHandleConnectionSuccessUnblacklistsBlacklistedNode(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{up: 1, down: 1}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	// Simulate the node already being blacklisted (a prior failure path).
	require.NoError(t, bl.Blacklist("n1", "prior failure"))
	svc := newTestService(t, Config{Strategy: StrategyRoundRobin}, src, fw, rec, bl)

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)
	assert.Equal(t, 1, rec.Successes("n1"))
	assert.Equal(t, 1, bl.Unblacklists("n1"), "success path must Unblacklist a blacklisted node")
	require.Contains(t, bl.hits, "n1", "blacklist marker still recorded from prior failure")
}

// TestHandleConnectionFailure increments failure and triggers blacklist at threshold.
func TestHandleConnectionFailure(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{err: errors.New("refused")}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, AutoBlacklist: true, UnhealthyThreshold: 3}
	svc := newTestService(t, cfg, src, fw, rec, bl)

	for i := 0; i < 3; i++ {
		svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)
	}
	assert.Equal(t, 3, rec.Failures("n1"))
	require.Contains(t, bl.hits, "n1")
	assert.Contains(t, bl.hits["n1"], "refused")
}

// TestHandleConnectionNoBlacklistBelowThreshold verifies blacklist only fires at threshold.
func TestHandleConnectionNoBlacklistBelowThreshold(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{err: errors.New("refused")}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, AutoBlacklist: true, UnhealthyThreshold: 5}
	svc := newTestService(t, cfg, src, fw, rec, bl)

	for i := 0; i < 4; i++ {
		svc.handleConnection(context.Background(), &fakeConn{}, "x:443", "", nil)
	}
	assert.Empty(t, bl.hits, "no blacklist below threshold")
}

// TestHandleConnectionAutoBlacklistDisabled verifies no blacklist when disabled.
func TestHandleConnectionAutoBlacklistDisabled(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{err: errors.New("refused")}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, AutoBlacklist: false, UnhealthyThreshold: 1}
	svc := newTestService(t, cfg, src, fw, rec, bl)
	svc.handleConnection(context.Background(), &fakeConn{}, "x:443", "", nil)
	assert.Empty(t, bl.hits)
}

// TestHandleConnectionNoNodes verifies a healthy-node-less source is a no-op.
func TestHandleConnectionNoNodes(t *testing.T) {
	src := &stubSource{nodes: nil}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	svc := newTestService(t, Config{}, src, fw, rec, bl)
	svc.handleConnection(context.Background(), &fakeConn{}, "x:443", "", nil)
	assert.Equal(t, 0, rec.TrafficLen())
	assert.Equal(t, 0, fw.calls)
}

// TestDisabledService verifies ports=0 is disabled and Start is a no-op.
func TestDisabledService(t *testing.T) {
	src := &stubSource{}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	svc := newTestService(t, Config{HTTPPort: 0, SOCKSPort: 0}, src, fw, rec, bl)
	require.True(t, svc.Disabled())
	require.NoError(t, svc.Start(context.Background()))
	h, socks := svc.Active()
	assert.False(t, h)
	assert.False(t, socks)
}

// TestStartStop verifies listeners open and close on a real port.
func TestStartStop(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	// Use port 0 to grab an ephemeral port from the OS.
	cfg := Config{HTTPPort: 0, SOCKSPort: 0, Strategy: StrategyRoundRobin}
	svc := newTestService(t, cfg, src, fw, rec, bl)
	require.True(t, svc.Disabled())

	// Re-enable with real ports via constructing a service bound to an ephemeral port.
	cfg = Config{HTTPPort: pickPort(t), SOCKSPort: 0, Strategy: StrategyRoundRobin}
	svc = newTestService(t, cfg, src, fw, rec, bl)
	require.False(t, svc.Disabled())
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()
	h, socks := svc.Active()
	assert.True(t, h)
	assert.False(t, socks)
}

// pickPort opens and closes a listener to reserve an ephemeral port.
func pickPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestNewSelectorUnknownDefaultsRoundRobin verifies an unknown strategy
// falls back to round-robin.
func TestNewSelectorUnknownDefaultsRoundRobin(t *testing.T) {
	s := NewSelector("nonsense")
	_, ok := s.Select([]model.Proxy{{ID: "x"}})
	assert.True(t, ok)
}

// TestHandleConnectionPinnedByRule verifies the C3 fix: when a routing rule's
// action is "proxy" with a non-empty target, handleConnection forwards through
// the pinned node (resolved via NodeByID) rather than running the selector over
// the healthy pool. The pinned node is used even though the pool contains other
// healthy nodes the selector would otherwise pick.
func TestHandleConnectionPinnedByRule(t *testing.T) {
	// Pool has n1 (would be picked by round-robin) but the rule pins to "pinned".
	pinned := model.Proxy{ID: "pinned", Scheme: model.SchemeHTTP}
	src := &stubSource{
		nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}},
		byID:  map[string]model.Proxy{"pinned": pinned},
	}
	fw := &stubForwarder{up: 1, down: 2}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	svc := newTestService(t, Config{Strategy: StrategyRoundRobin}, src, fw, rec, bl)
	svc.UpdateRules([]RuleConfig{{Match: "example.com", Action: RuleActionProxy, Target: "pinned"}})

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)
	assert.Equal(t, 1, fw.calls)
	assert.Equal(t, [2]uint64{1, 2}, rec.Traffic("pinned"), "traffic attributed to the pinned node")
	assert.Equal(t, 0, rec.Successes("n1"), "pool node not used while a pin is active")
	assert.Equal(t, 1, rec.Successes("pinned"))
}

// TestHandleConnectionPinnedNodeMissingFallsBack verifies that when a rule pins
// to a target node that is not eligible (NodeByID returns ErrNoHealthy),
// handleConnection falls back to the default selector instead of dropping the
// connection — matching the NodeByID contract.
func TestHandleConnectionPinnedNodeMissingFallsBack(t *testing.T) {
	src := &stubSource{
		nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}},
		byID:  map[string]model.Proxy{}, // "missing" not present -> ErrNoHealthy
	}
	fw := &stubForwarder{up: 5, down: 6}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	svc := newTestService(t, Config{Strategy: StrategyRoundRobin}, src, fw, rec, bl)
	svc.UpdateRules([]RuleConfig{{Match: "example.com", Action: RuleActionProxy, Target: "missing"}})

	svc.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)
	assert.Equal(t, 1, fw.calls, "fallback to the selector still forwards the connection")
	assert.Equal(t, [2]uint64{5, 6}, rec.Traffic("n1"), "fallback selected the pool node")
}

// TestHandleConnectionRejectRuleDoesNotPin verifies a "reject" rule never pins
// (pinnedNodeID only returns a target for the "proxy" action); handleConnection
// still runs, but the caller (serveHTTPConn/serveSOCKSConn) is the one that
// honours reject — here we just confirm pin resolution is empty for reject.
func TestHandleConnectionRejectRuleDoesNotPin(t *testing.T) {
	svc := newTestService(t, Config{Strategy: StrategyRoundRobin},
		&stubSource{nodes: []model.Proxy{{ID: "n1"}}},
		&stubForwarder{}, newStubRecorder(), &stubBlacklister{})
	svc.UpdateRules([]RuleConfig{{Match: "example.com", Action: RuleActionReject, Target: "whatever"}})
	assert.Empty(t, svc.pinnedNodeID("example.com:443"))
}

// --- §9 lease persistence wiring tests -----------------------------------
//
// These cover the entry-layer wiring surface only: WithLeaseStore injection
// (nil is a no-op, a real store replaces the in-memory table) and the
// RestoreLeases/PersistLeases pass-through to the sticky table (nil store =
// no-op returning nil, real store writes/reads the bbolt file). The full
// Persist/Restore round-trip semantics (expiry drop, IP-counter rebuild) are
// covered by internal/sticky/lease_store_test.go, which can reach the
// package-private lease-table fields; the entry layer only needs to confirm
// it forwards correctly.

// TestRestorePersistLeases_NilStoreNoOp verifies that a Service built
// without WithLeaseStore (the default, in-memory table) reports nil from
// RestoreLeases and PersistLeases and never touches the filesystem. This is
// the default config path: lease_store_path empty → pure in-memory.
func TestRestorePersistLeases_NilStoreNoOp(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	svc := newTestService(t, Config{Strategy: StrategyRoundRobin}, src, fw, rec, bl)

	// Neither should error or panic on a nil store.
	if err := svc.RestoreLeases(context.Background()); err != nil {
		t.Errorf("RestoreLeases with nil store = %v; want nil", err)
	}
	if err := svc.PersistLeases(context.Background()); err != nil {
		t.Errorf("PersistLeases with nil store = %v; want nil", err)
	}
}

// TestWithLeaseStore_PersistWritesFile verifies that a Service built with a
// real bbolt lease store writes a non-empty bbolt file when PersistLeases is
// called, and that RestoreLeases on a fresh service backed by the same file
// returns nil without error. It does not assert lease contents (the entry
// layer exposes no lease query); the round-trip correctness is asserted in
// internal/sticky/lease_store_test.go.
func TestWithLeaseStore_PersistWritesFile(t *testing.T) {
	path := t.TempDir() + "/leases.db"

	// Phase 1: build a service with a real lease store, Persist, close store.
	ls1, err := sticky.OpenBoltLeaseStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ls1.Close() })

	src := &stubSource{nodes: []model.Proxy{{ID: "n1", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{}
	rec := newStubRecorder()
	bl := &stubBlacklister{}
	cfg := Config{Strategy: StrategyRoundRobin, Sticky: StickyConfig{Enabled: true, TTLSeconds: 300}}
	svc1 := New(cfg, src,
		WithForwarder(fw),
		WithRecorder(rec),
		WithBlacklister(bl),
		WithLeaseStore(ls1),
	)

	// Persist an empty live lease set (no connections made). This must still
	// produce a valid bbolt file on disk (the bucket exists; SaveLeases is a
	// full-snapshot replace that leaves an empty bucket).
	require.NoError(t, svc1.PersistLeases(context.Background()))

	// The file must exist and be non-empty (bbolt writes at least the header).
	info, err := os.Stat(path)
	require.NoError(t, err, "lease store file should exist after Persist")
	assert.Greater(t, info.Size(), int64(0), "lease store file should be non-empty")

	// Restore on the same service is a no-op-ish read (empty bucket → no leases);
	// it must not error. The full round-trip (Persist with leases, then Restore
	// in a fresh process) is covered by the sticky package tests.
	require.NoError(t, svc1.RestoreLeases(context.Background()))

	// Phase 2: a fresh service backed by a re-opened store at the same path
	// (simulating a restart) must Restore without error. We do not assert
	// lease contents here — the entry layer exposes no query surface, and
	// the round-trip is already validated in internal/sticky.
	_ = ls1.Close()
	ls2, err := sticky.OpenBoltLeaseStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ls2.Close() })
	svc2 := New(cfg, src,
		WithForwarder(fw),
		WithRecorder(rec),
		WithBlacklister(bl),
		WithLeaseStore(ls2),
	)
	require.NoError(t, svc2.RestoreLeases(context.Background()))
}
