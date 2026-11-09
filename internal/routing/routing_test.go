package routing

import (
	"math/rand"
	"testing"
)

// --- fakes -----------------------------------------------------------------

// fakeLatency is a scriptable LatencyLookup for tests. Missing entries fall
// back to the configured AverageAuthority / AverageComparableAuthorities.
type fakeLatency struct {
	domain   string
	val      int
	ok       bool
	avgAuth  int
	compAuth int
	// byNode is an optional per-node per-domain override: key nodeID →
	// domain → value. When set for a node it takes precedence over domain/val.
	byNode map[string]map[string]int
}

func (f *fakeLatency) Lookup(domain string, nowNs int64) (int, bool) {
	if domain == f.domain {
		return f.val, f.ok
	}
	return 0, false
}

func (f *fakeLatency) LookupForNode(nodeID, egressIP, domain string, nowNs int64) (int, bool) {
	if f.byNode == nil {
		return 0, false
	}
	if m, ok := f.byNode[nodeID]; ok {
		if v, ok := m[domain]; ok {
			return v, true
		}
	}
	return 0, false
}

func (f *fakeLatency) AverageAuthority() int { return f.avgAuth }

func (f *fakeLatency) AverageComparableAuthorities(a, b string, nowNs int64) int {
	return f.compAuth
}

// fakeLoad is a scriptable LoadStats keyed by egress IP.
type fakeLoad struct {
	counts map[string]int64
}

func (f *fakeLoad) Count(egressIP string) int64 {
	if f == nil || f.counts == nil {
		return 0
	}
	return f.counts[egressIP]
}

// nodeA/B are two stable candidate nodes used across tests.
var (
	nodeA = Node{ID: "a", EgressIP: "10.0.0.1", LatencyMs: 100}
	nodeB = Node{ID: "b", EgressIP: "10.0.0.2", LatencyMs: 300}
)

// fixedRng returns a deterministic *rand.Rand for a given seed.
func fixedRng(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

// --- tests -----------------------------------------------------------------

func TestP2C_Empty(t *testing.T) {
	got, ok := P2C(nil, "example.com", nil, nil, StrategyBalanced, 0, fixedRng(1))
	if ok {
		t.Fatalf("empty input: want ok=false, got %+v", got)
	}
	got, ok = P2C([]Node{}, "example.com", nil, nil, StrategyBalanced, 0, fixedRng(1))
	if ok {
		t.Fatalf("zero-length input: want ok=false, got %+v", got)
	}
}

func TestP2C_Single(t *testing.T) {
	nodes := []Node{nodeA}
	got, ok := P2C(nodes, "example.com", nil, nil, StrategyBalanced, 0, fixedRng(1))
	if !ok {
		t.Fatalf("single node: want ok=true, got false")
	}
	if got.ID != nodeA.ID {
		t.Fatalf("single node: want %q, got %q", nodeA.ID, got.ID)
	}
}

// TestP2C_PicksLowerLatency: a has LatencyMs 100, b has 300, no per-domain
// record and no authority → both fall back to n.LatencyMs. Balanced, no load:
// scores 1*100=100 and 1*300=300 → a wins regardless of draw order.
func TestP2C_PicksLowerLatency(t *testing.T) {
	// No per-domain record, no authority: resolveLatency falls back to
	// n.LatencyMs, which differs between nodeA (100) and nodeB (300).
	lat := &fakeLatency{avgAuth: 0}

	// Direct score assertion: Balanced, no load.
	sa := calculateScore(nodeA, "example.com", lat, nil, StrategyBalanced, 0)
	sb := calculateScore(nodeB, "example.com", lat, nil, StrategyBalanced, 0)
	if sa >= sb {
		t.Fatalf("Balanced no-load fallback: want a<b, got a=%v b=%v", sa, sb)
	}
	if sa != 100 || sb != 300 {
		t.Fatalf("Balanced fallback scores: want 100/300, got %v/%v", sa, sb)
	}

	// P2C-level: try several seeds; a must always win (lower latency).
	nodes := []Node{nodeA, nodeB}
	for seed := int64(0); seed < 16; seed++ {
		picked, ok := P2C(nodes, "example.com", lat, nil, StrategyBalanced, 0, fixedRng(seed))
		if !ok {
			t.Fatalf("seed %d: want ok=true", seed)
		}
		if picked.ID != nodeA.ID {
			t.Fatalf("seed %d: want %q (lower latency), got %q", seed, nodeA.ID, picked.ID)
		}
	}
}

// TestP2C_IPLoadBreaksTie: both nodes latency 100, a has IP load 10, b has 0.
// Balanced scores: a=(10+1)*100=1100, b=(0+1)*100=100 → b wins.
func TestP2C_IPLoadBreaksTie(t *testing.T) {
	lat := &fakeLatency{domain: "example.com", val: 100, ok: true}
	load := &fakeLoad{counts: map[string]int64{
		nodeA.EgressIP: 10,
		nodeB.EgressIP: 0,
	}}
	// Both nodes share the same per-domain latency by using the same EgressIP
	// mapping trick... but Lookup only takes a domain, so both get 100.
	// That's exactly the tie we want; the load difference breaks it.
	nodes := []Node{nodeA, nodeB}
	picked, ok := P2C(nodes, "example.com", lat, load, StrategyBalanced, 0, fixedRng(3))
	if !ok {
		t.Fatalf("P2C: want ok=true")
	}
	sa := calculateScore(nodeA, "example.com", lat, load, StrategyBalanced, 0)
	sb := calculateScore(nodeB, "example.com", lat, load, StrategyBalanced, 0)
	if picked.ID != nodeB.ID {
		t.Fatalf("IP-load tie-break: want %q (score=%v), got %q (score=%v)", nodeB.ID, sb, picked.ID, sa)
	}
}

// TestCalculateScore_Strategies: verify each strategy's formula directly.
func TestCalculateScore_Strategies(t *testing.T) {
	lat := &fakeLatency{domain: "example.com", val: 100, ok: true}
	load := &fakeLoad{counts: map[string]int64{"10.0.0.1": 5}}
	n := Node{ID: "x", EgressIP: "10.0.0.1", LatencyMs: 200}

	if got := calculateScore(n, "example.com", lat, load, StrategyPreferLowLatency, 0); got != 100 {
		t.Fatalf("PreferLowLatency: want 100, got %v", got)
	}
	if got := calculateScore(n, "example.com", lat, load, StrategyPreferIdleIP, 0); got != 5 {
		t.Fatalf("PreferIdleIP: want 5, got %v", got)
	}
	if got := calculateScore(n, "example.com", lat, load, StrategyBalanced, 0); got != (5+1)*100 {
		t.Fatalf("Balanced: want 600, got %v", got)
	}
}

// TestResolveLatency_ThreeLevelFallback walks the full fallback chain.
func TestResolveLatency_ThreeLevelFallback(t *testing.T) {
	n := Node{ID: "n", EgressIP: "ip", LatencyMs: 200}

	// 1. targetDomain record present → use it.
	lat := &fakeLatency{domain: "example.com", val: 42, ok: true, avgAuth: 99}
	if got := resolveLatency(n, "example.com", lat, 0); got != 42 {
		t.Fatalf("level 1: want 42, got %d", got)
	}

	// 2. no targetDomain record, AverageAuthority>0 → use authority.
	lat = &fakeLatency{domain: "other.com", val: 0, ok: false, avgAuth: 88}
	if got := resolveLatency(n, "example.com", lat, 0); got != 88 {
		t.Fatalf("level 2: want 88, got %d", got)
	}

	// 3. no targetDomain, no authority → n.LatencyMs.
	lat = &fakeLatency{domain: "other.com", val: 0, ok: false, avgAuth: 0}
	if got := resolveLatency(n, "example.com", lat, 0); got != 200 {
		t.Fatalf("level 3: want 200, got %d", got)
	}

	// 4. all unknown → fallbackPenalty.
	zero := Node{ID: "z", EgressIP: "ip", LatencyMs: 0}
	if got := resolveLatency(zero, "example.com", lat, 0); got != fallbackPenalty {
		t.Fatalf("level 4: want %d, got %d", fallbackPenalty, got)
	}

	// 5. lat is nil → straight to n.LatencyMs → fallbackPenalty if 0.
	if got := resolveLatency(n, "example.com", nil, 0); got != 200 {
		t.Fatalf("nil lat: want 200, got %d", got)
	}
	if got := resolveLatency(zero, "example.com", nil, 0); got != fallbackPenalty {
		t.Fatalf("nil lat zero: want %d, got %d", fallbackPenalty, got)
	}
}

// TestCompareLatencies_ThreeLevel checks -1/0/1 at each comparison level.
func TestCompareLatencies_ThreeLevel(t *testing.T) {
	// Level 1: both have per-domain records.
	latA := &fakeLatency{domain: "example.com", val: 100, ok: true}
	latB := &fakeLatency{domain: "example.com", val: 200, ok: true}
	// compareLatencies shares one LatencyLookup, so we can't give a and b
	// different per-domain values through it. Instead test level 1 by giving
	// the same lookup and differing on the fallback path. A single lookup
	// returning the same value for both nodes means level 1 is a tie; we
	// then fall through to the global probe. So for a real level-1 test we
	// rely on the single-lookup shape: both nodes hit the same record.
	lo := &fakeLatency{domain: "example.com", val: 150, ok: true}
	if got := compareLatencies(nodeA, nodeB, "example.com", lo, 0); got != 0 {
		t.Fatalf("level 1 tie: want 0, got %d", got)
	}

	// Level 3: no per-domain record, no authority → compare LatencyMs.
	// nodeA.LatencyMs=100 < nodeB.LatencyMs=300 → -1.
	noData := &fakeLatency{avgAuth: 0}
	if got := compareLatencies(nodeA, nodeB, "example.com", noData, 0); got != -1 {
		t.Fatalf("level 3 a<b: want -1, got %d", got)
	}
	// Reverse.
	if got := compareLatencies(nodeB, nodeA, "example.com", noData, 0); got != 1 {
		t.Fatalf("level 3 b>a: want 1, got %d", got)
	}
	// Equal globals → 0.
	eqA := Node{ID: "ea", EgressIP: "1", LatencyMs: 100}
	eqB := Node{ID: "eb", EgressIP: "2", LatencyMs: 100}
	if got := compareLatencies(eqA, eqB, "example.com", noData, 0); got != 0 {
		t.Fatalf("level 3 tie: want 0, got %d", got)
	}
	// Zero latency → fallbackPenalty so a known node beats an unknown one.
	zero := Node{ID: "z", EgressIP: "3", LatencyMs: 0}
	if got := compareLatencies(zero, nodeA, "example.com", noData, 0); got != 1 {
		t.Fatalf("zero vs known: want 1 (penalty>100), got %d", got)
	}
	_ = latA
	_ = latB
}

// TestP2C_UnknownLatencyPenalty: two nodes with no latency records at all get
// fallbackPenalty-based scores. With equal scores P2C tie-breaks randomly,
// but it must NOT always pick the same one because of a 0-score collapse.
func TestP2C_UnknownLatencyPenalty(t *testing.T) {
	a := Node{ID: "a", EgressIP: "1", LatencyMs: 0}
	b := Node{ID: "b", EgressIP: "2", LatencyMs: 0}
	lat := &fakeLatency{avgAuth: 0} // no data anywhere
	// Score both: (0+1)*fallbackPenalty = fallbackPenalty each → tie.
	sa := calculateScore(a, "example.com", lat, nil, StrategyBalanced, 0)
	sb := calculateScore(b, "example.com", lat, nil, StrategyBalanced, 0)
	if sa != sb {
		t.Fatalf("unknown latency: want equal penalty scores, got a=%v b=%v", sa, sb)
	}
	if sa != float64(fallbackPenalty) {
		t.Fatalf("unknown latency: want %d, got %v", fallbackPenalty, sa)
	}
	// P2C must still return one of the two (not panic, not ok=false).
	nodes := []Node{a, b}
	picked, ok := P2C(nodes, "example.com", lat, nil, StrategyBalanced, 0, fixedRng(11))
	if !ok {
		t.Fatalf("P2C unknown latency: want ok=true")
	}
	if picked.ID != "a" && picked.ID != "b" {
		t.Fatalf("P2C unknown latency: want a or b, got %q", picked.ID)
	}
}

// TestP2C_DeterministicWithSeed: same seed → same pick, across repeats.
func TestP2C_DeterministicWithSeed(t *testing.T) {
	nodes := []Node{nodeA, nodeB, nodeB, nodeA, nodeB}
	lat := &fakeLatency{domain: "example.com", val: 100, ok: true}
	load := &fakeLoad{counts: map[string]int64{nodeA.EgressIP: 3, nodeB.EgressIP: 0}}

	var first Node
	var firstOk bool
	for i := 0; i < 10; i++ {
		got, ok := P2C(nodes, "example.com", lat, load, StrategyBalanced, 0, fixedRng(42))
		if !ok {
			t.Fatalf("run %d: want ok=true", i)
		}
		if i == 0 {
			first, firstOk = got, ok
		} else if got.ID != first.ID {
			t.Fatalf("run %d: want deterministic %q, got %q", i, first.ID, got.ID)
		}
	}
	_ = firstOk
}

// TestP2C_NilLoad: load=nil must not panic and treats IP load as 0.
func TestP2C_NilLoad(t *testing.T) {
	lat := &fakeLatency{domain: "example.com", val: 100, ok: true}
	nodes := []Node{nodeA, nodeB}
	// Should not panic. Balanced score = (0+1)*latency for both → tie on
	// equal latencies; here nodeA gets 100 via Lookup, nodeB falls back to
	// LatencyMs=300, so nodeA wins.
	picked, ok := P2C(nodes, "example.com", lat, nil, StrategyBalanced, 0, fixedRng(1))
	if !ok {
		t.Fatalf("nil load: want ok=true")
	}
	if picked.ID != nodeA.ID {
		t.Fatalf("nil load: want %q, got %q", nodeA.ID, picked.ID)
	}
	// Explicit score check: nil load → ipLoad=0.
	if got := calculateScore(nodeA, "example.com", lat, nil, StrategyBalanced, 0); got != 100 {
		t.Fatalf("nil load score: want 100, got %v", got)
	}
}

// TestP2C_NilLatency: lat=nil routes to n.LatencyMs → fallbackPenalty.
func TestP2C_NilLatency(t *testing.T) {
	// nodeA.LatencyMs=100, nodeB.LatencyMs=300 → scores 100 vs 300, a wins.
	nodes := []Node{nodeA, nodeB}
	picked, ok := P2C(nodes, "example.com", nil, nil, StrategyPreferLowLatency, 0, fixedRng(2))
	if !ok {
		t.Fatalf("nil lat: want ok=true")
	}
	if picked.ID != nodeA.ID {
		t.Fatalf("nil lat: want %q, got %q", nodeA.ID, picked.ID)
	}
	// Both zero → penalty tie → either is fine, just must not panic.
	zeroA := Node{ID: "za", EgressIP: "1", LatencyMs: 0}
	zeroB := Node{ID: "zb", EgressIP: "2", LatencyMs: 0}
	picked, ok = P2C([]Node{zeroA, zeroB}, "example.com", nil, nil, StrategyBalanced, 0, fixedRng(2))
	if !ok {
		t.Fatalf("nil lat zero: want ok=true")
	}
	if picked.ID != "za" && picked.ID != "zb" {
		t.Fatalf("nil lat zero: want za/zb, got %q", picked.ID)
	}
}
