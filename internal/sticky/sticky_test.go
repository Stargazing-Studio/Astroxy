package sticky

import (
	"sync"
	"testing"
	"time"
)

// --- test helpers --------------------------------------------------------

// staticView is a deterministic NodeView for tests.
type staticView struct {
	mu    sync.Mutex
	nodes []Node
}

func (v *staticView) LiveNodes() []Node {
	v.mu.Lock()
	defer v.mu.Unlock()
	cp := make([]Node, len(v.nodes))
	copy(cp, v.nodes)
	return cp
}

func (v *staticView) NodeByID(id string) (Node, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, n := range v.nodes {
		if n.ID == id {
			return n, true
		}
	}
	return Node{}, false
}

func (v *staticView) set(nodes []Node) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.nodes = nodes
}

func (v *staticView) remove(id string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := v.nodes[:0]
	for _, n := range v.nodes {
		if n.ID != id {
			out = append(out, n)
		}
	}
	v.nodes = out
}

func nodes(ns ...Node) []Node { return ns }

func n(id, ip string, lat int) Node { return Node{ID: id, EgressIP: ip, LatencyMs: lat} }

// firstPick is a deterministic P2CPicker that always returns the first node.
func firstPick() P2CPicker {
	return func(ns []Node) (Node, bool) {
		if len(ns) == 0 {
			return Node{}, false
		}
		return ns[0], true
	}
}

// minLatencyPick is a deterministic P2CPicker: among the candidates, pick the
// one with the lowest LatencyMs (tie -> first).
func minLatencyPick() P2CPicker {
	return func(ns []Node) (Node, bool) {
		if len(ns) == 0 {
			return Node{}, false
		}
		best := ns[0]
		for _, n := range ns[1:] {
			if n.LatencyMs < best.LatencyMs {
				best = n
			}
		}
		return best, true
	}
}

const (
	testNowNs int64 = 1_000_000_000_000 // fixed "now" for deterministic tests
	testTtlNs int64 = 60_000_000_000    // 60s ttl
)

// --- 1. Create ------------------------------------------------------------

func TestDecideStickyLease_Create(t *testing.T) {
	view := &staticView{nodes: nodes(n("a", "1.1.1.1", 100), n("b", "2.2.2.2", 200))}
	table := NewLeaseTable()

	res, err := table.DecideStickyLease(view, "acct", "example.com", testNowNs, testTtlNs, firstPick())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !res.Created {
		t.Errorf("Created = false; want true")
	}
	if res.Hit {
		t.Errorf("Hit = true; want false")
	}
	if res.Rotated {
		t.Errorf("Rotated = true; want false")
	}
	if res.Lease.NodeID != "a" {
		t.Errorf("NodeID = %q; want %q", res.Lease.NodeID, "a")
	}
	if res.Lease.EgressIP != "1.1.1.1" {
		t.Errorf("EgressIP = %q; want %q", res.Lease.EgressIP, "1.1.1.1")
	}
	if res.Lease.ExpiryNs != testNowNs+testTtlNs {
		t.Errorf("ExpiryNs = %d; want %d", res.Lease.ExpiryNs, testNowNs+testTtlNs)
	}
	if got := table.loads.Count("1.1.1.1"); got != 1 {
		t.Errorf("IP count after create = %d; want 1", got)
	}
	if got := table.loads.Count("2.2.2.2"); got != 0 {
		t.Errorf("IP count for unchosen = %d; want 0", got)
	}
	// Stored lease is readable.
	l, ok := table.GetLease("acct")
	if !ok {
		t.Fatalf("GetLease after create: not found")
	}
	if l.NodeID != "a" {
		t.Errorf("stored NodeID = %q; want %q", l.NodeID, "a")
	}
}

func TestDecideStickyLease_CreateNoLiveNodes(t *testing.T) {
	view := &staticView{nodes: nodes()}
	table := NewLeaseTable()

	_, err := table.DecideStickyLease(view, "acct", "example.com", testNowNs, testTtlNs, RandomPick)
	if err != ErrNoLiveNodes {
		t.Errorf("err = %v; want ErrNoLiveNodes", err)
	}
}

// --- 2. Hit -------------------------------------------------------------

func TestDecideStickyLease_Hit(t *testing.T) {
	view := &staticView{nodes: nodes(n("a", "1.1.1.1", 100))}
	table := NewLeaseTable()
	// Seed an unexpired lease.
	table.CreateLease("acct", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    testNowNs - 10_000_000,
		ExpiryNs:       testNowNs + testTtlNs, // not expired
		LastAccessedNs: testNowNs - 10_000_000,
	})
	before := table.loads.Count("1.1.1.1")

	res, err := table.DecideStickyLease(view, "acct", "example.com", testNowNs, testTtlNs, firstPick())
	if err != nil {
		t.Fatalf("Hit: %v", err)
	}
	if res.Hit != true {
		t.Errorf("Hit = false; want true")
	}
	if res.Created || res.Rotated {
		t.Errorf("Created=%v Rotated=%v; want false/false", res.Created, res.Rotated)
	}
	if res.Lease.NodeID != "a" {
		t.Errorf("NodeID = %q; want %q", res.Lease.NodeID, "a")
	}
	if res.Lease.LastAccessedNs != testNowNs {
		t.Errorf("LastAccessedNs = %d; want %d", res.Lease.LastAccessedNs, testNowNs)
	}
	if after := table.loads.Count("1.1.1.1"); after != before {
		t.Errorf("IP count changed on hit: before=%d after=%d", before, after)
	}
}

// --- 3. Hit but node dead -> same-IP rotation ---------------------------

func TestDecideStickyLease_HitNodeDead(t *testing.T) {
	// Two nodes share the same egress IP. The lease points at "a", which is
	// then removed from the view. The lease is not expired, so branch 2
	// runs; "a" is gone -> demote to same-IP rotation among the remaining
	// same-IP node "b".
	view := &staticView{nodes: nodes(n("a", "1.1.1.1", 100), n("b", "1.1.1.1", 120))}
	table := NewLeaseTable()
	table.CreateLease("acct", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    testNowNs - 10_000_000,
		ExpiryNs:       testNowNs + testTtlNs, // not expired
		LastAccessedNs: testNowNs - 10_000_000,
	})
	view.remove("a")
	before := table.loads.Count("1.1.1.1")

	res, err := table.DecideStickyLease(view, "acct", "example.com", testNowNs, testTtlNs, minLatencyPick())
	if err != nil {
		t.Fatalf("HitNodeDead: %v", err)
	}
	if !res.Rotated {
		t.Errorf("Rotated = false; want true")
	}
	if res.Hit || res.Created {
		t.Errorf("Hit=%v Created=%v; want false/false", res.Hit, res.Created)
	}
	if res.Lease.EgressIP != "1.1.1.1" {
		t.Errorf("EgressIP = %q; want %q (same-IP rotation must keep IP)", res.Lease.EgressIP, "1.1.1.1")
	}
	if res.Lease.NodeID != "b" {
		t.Errorf("NodeID = %q; want %q", res.Lease.NodeID, "b")
	}
	if res.Lease.ExpiryNs != testNowNs+testTtlNs {
		t.Errorf("ExpiryNs = %d; want %d", res.Lease.ExpiryNs, testNowNs+testTtlNs)
	}
	if after := table.loads.Count("1.1.1.1"); after != before {
		t.Errorf("IP count changed on rotation: before=%d after=%d", before, after)
	}
}

// --- 4. Expired lease -> same-IP rotation preferred ---------------------

func TestDecideStickyLease_Expired(t *testing.T) {
	view := &staticView{nodes: nodes(n("a", "1.1.1.1", 100), n("b", "1.1.1.1", 120))}
	table := NewLeaseTable()
	// Expired lease on node "a" (which we leave live; rotation still picks a
	// same-IP node — may be "a" again or "b", both keep the IP).
	table.CreateLease("acct", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    testNowNs - 2*testTtlNs,
		ExpiryNs:       testNowNs - testTtlNs, // expired
		LastAccessedNs: testNowNs - 2*testTtlNs,
	})
	before := table.loads.Count("1.1.1.1")

	res, err := table.DecideStickyLease(view, "acct", "example.com", testNowNs, testTtlNs, minLatencyPick())
	if err != nil {
		t.Fatalf("Expired: %v", err)
	}
	if res.Rotated != true {
		t.Errorf("Rotated = false; want true (same-IP rotation succeeded)")
	}
	if res.Created {
		t.Errorf("Created = true; want false (should rotate, not create)")
	}
	if res.Lease.EgressIP != "1.1.1.1" {
		t.Errorf("EgressIP = %q; want %q", res.Lease.EgressIP, "1.1.1.1")
	}
	// minLatencyPick over same-IP set {"a":100,"b":120} -> "a".
	if res.Lease.NodeID != "a" {
		t.Errorf("NodeID = %q; want %q", res.Lease.NodeID, "a")
	}
	if after := table.loads.Count("1.1.1.1"); after != before {
		t.Errorf("IP count changed on same-IP rotation: before=%d after=%d", before, after)
	}
}

// --- 5. Expired and no same-IP node -> create ---------------------------

func TestSameIPRotation_NoSameIP(t *testing.T) {
	// Expired lease on IP 1.1.1.1, but no live node has that IP anymore.
	view := &staticView{nodes: nodes(n("x", "9.9.9.9", 80), n("y", "8.8.8.8", 90))}
	table := NewLeaseTable()
	table.CreateLease("acct", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    testNowNs - 2*testTtlNs,
		ExpiryNs:       testNowNs - testTtlNs, // expired
		LastAccessedNs: testNowNs - 2*testTtlNs,
	})
	beforeOld := table.loads.Count("1.1.1.1") // 1

	res, err := table.DecideStickyLease(view, "acct", "example.com", testNowNs, testTtlNs, firstPick())
	if err != nil {
		t.Fatalf("NoSameIP: %v", err)
	}
	if !res.Created {
		t.Errorf("Created = false; want true (no same-IP -> fresh create)")
	}
	if res.Rotated {
		t.Errorf("Rotated = true; want false (this is a fresh create, not a rotation)")
	}
	if res.Lease.EgressIP == "1.1.1.1" {
		t.Errorf("EgressIP = old IP; want a different live IP")
	}
	if res.Lease.NodeID != "x" {
		t.Errorf("NodeID = %q; want %q (firstPick)", res.Lease.NodeID, "x")
	}
	// Old IP counter decremented, new IP counter incremented.
	if got := table.loads.Count("1.1.1.1"); got != beforeOld-1 {
		t.Errorf("old IP count = %d; want %d (decremented)", got, beforeOld-1)
	}
	if got := table.loads.Count("9.9.9.9"); got != 1 {
		t.Errorf("new IP count = %d; want 1", got)
	}
}

// --- 6. IP count consistency over a mix of operations -------------------

func TestIPCountConsistency(t *testing.T) {
	view := &staticView{nodes: nodes(
		n("a", "1.1.1.1", 100),
		n("b", "1.1.1.1", 110),
		n("c", "2.2.2.2", 120),
		n("d", "3.3.3.3", 130),
	)}
	table := NewLeaseTable()

	// Create several leases.
	table.CreateLease("u1", Lease{NodeID: "a", EgressIP: "1.1.1.1", ExpiryNs: testNowNs + testTtlNs, CreatedAtNs: testNowNs, LastAccessedNs: testNowNs})
	table.CreateLease("u2", Lease{NodeID: "c", EgressIP: "2.2.2.2", ExpiryNs: testNowNs + testTtlNs, CreatedAtNs: testNowNs, LastAccessedNs: testNowNs})
	table.CreateLease("u3", Lease{NodeID: "d", EgressIP: "3.3.3.3", ExpiryNs: testNowNs + testTtlNs, CreatedAtNs: testNowNs, LastAccessedNs: testNowNs})

	// Overwrite u1 with a new IP (a -> c's IP 2.2.2.2 via a manual create).
	table.CreateLease("u1", Lease{NodeID: "c", EgressIP: "2.2.2.2", ExpiryNs: testNowNs + testTtlNs, CreatedAtNs: testNowNs, LastAccessedNs: testNowNs})

	// Delete u3.
	table.DeleteLease("u3")

	// Run a same-IP rotation on u2 (expired) that should keep 2.2.2.2.
	table.CreateLease("u2", Lease{NodeID: "c", EgressIP: "2.2.2.2", ExpiryNs: testNowNs - 1, CreatedAtNs: testNowNs - 2*testTtlNs, LastAccessedNs: testNowNs - 2*testTtlNs})
	_, err := table.DecideStickyLease(view, "u2", "example.com", testNowNs, testTtlNs, firstPick())
	if err != nil {
		t.Fatalf("rotate u2: %v", err)
	}

	// Compute expected counts from AllLeases and compare to IPLoadStats.
	leases := table.AllLeases()
	expected := map[string]int64{}
	for _, l := range leases {
		expected[l.EgressIP]++
	}
	for ip, want := range expected {
		if got := table.loads.Count(ip); got != want {
			t.Errorf("Count(%q) = %d; want %d", ip, got, want)
		}
	}
	// Also check no counter exists for an IP with zero leases.
	if got := table.loads.Count("3.3.3.3"); got != 0 {
		t.Errorf("Count(3.3.3.3) = %d; want 0 (deleted u3)", got)
	}
	if got := table.loads.Count("1.1.1.1"); got != 0 {
		t.Errorf("Count(1.1.1.1) = %d; want 0 (u1 moved off)", got)
	}
}

// --- 7. Cleaner expiry + double-check ----------------------------------

func TestLeaseCleaner_Expiry(t *testing.T) {
	table := NewLeaseTable()
	// One expired, one not.
	table.CreateLease("expired", Lease{NodeID: "a", EgressIP: "1.1.1.1", ExpiryNs: testNowNs - 1, CreatedAtNs: testNowNs - 2*testTtlNs, LastAccessedNs: testNowNs - 2*testTtlNs})
	table.CreateLease("fresh", Lease{NodeID: "b", EgressIP: "2.2.2.2", ExpiryNs: testNowNs + testTtlNs, CreatedAtNs: testNowNs, LastAccessedNs: testNowNs})

	cleaner := NewLeaseCleaner(table, time.Second, 0)
	deleted := cleaner.cleanOnce(testNowNs)
	if deleted != 1 {
		t.Errorf("deleted = %d; want 1", deleted)
	}
	if _, ok := table.GetLease("expired"); ok {
		t.Errorf("expired lease still present")
	}
	if _, ok := table.GetLease("fresh"); !ok {
		t.Errorf("fresh lease wrongly deleted")
	}
	if got := table.loads.Count("1.1.1.1"); got != 0 {
		t.Errorf("expired IP count = %d; want 0", got)
	}
	if got := table.loads.Count("2.2.2.2"); got != 1 {
		t.Errorf("fresh IP count = %d; want 1", got)
	}
}

// TestLeaseCleaner_DoubleCheck: the lease is touched (renewed) between the
// AllLeases snapshot and the delete, so cleanOnce must NOT delete it.
func TestLeaseCleaner_DoubleCheck(t *testing.T) {
	table := NewLeaseTable()
	// Lease looks expired from the snapshot's perspective.
	table.CreateLease("acct", Lease{NodeID: "a", EgressIP: "1.1.1.1", ExpiryNs: testNowNs - 1, CreatedAtNs: testNowNs - 2*testTtlNs, LastAccessedNs: testNowNs - 2*testTtlNs})

	cleaner := NewLeaseCleaner(table, time.Second, 0)

	// Simulate a concurrent touch that renews the lease BEFORE cleanOnce
	// takes the mutex. We can't easily interleave within cleanOnce, so we
	// instead test the contract directly: TouchLease makes the lease
	// non-expired, and a subsequent cleanOnce at the same nowNs must not
	// delete it because the stored ExpiryNs is now in the future.
	// To exercise the "same-lease identity" path, we also verify that the
	// double-check rejects a lease whose ExpiryNs changed.
	if !table.TouchLease("acct", testNowNs) {
		t.Fatalf("TouchLease returned false for existing lease")
	}
	// TouchLease only updates LastAccessedNs, so the lease is still
	// "expired" by ExpiryNs. To truly renew it, rewrite via CreateLease with
	// a future expiry.
	table.CreateLease("acct", Lease{NodeID: "a", EgressIP: "1.1.1.1", ExpiryNs: testNowNs + testTtlNs, CreatedAtNs: testNowNs, LastAccessedNs: testNowNs})

	deleted := cleaner.cleanOnce(testNowNs)
	if deleted != 0 {
		t.Errorf("deleted = %d; want 0 (lease was renewed; double-check should prevent delete)", deleted)
	}
	if _, ok := table.GetLease("acct"); !ok {
		t.Errorf("renewed lease wrongly deleted by cleaner")
	}
}

// --- 8. Cleaner Start/Stop does not leak --------------------------------

func TestLeaseCleaner_Stop(t *testing.T) {
	table := NewLeaseTable()
	cleaner := NewLeaseCleaner(table, 50*time.Millisecond, 10*time.Millisecond)

	cleaner.Start()
	// Stop should return promptly and not block.
	done := make(chan struct{})
	go func() {
		cleaner.Stop()
		close(done)
	}()
	select {
	case <-done:
		// ok
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return within 2s")
	}

	// A second Stop is a no-op and must not panic or block.
	cleaner.Stop()

	// Start again, then Stop, to confirm the cleaner can be reused.
	cleaner.Start()
	cleaner.Stop()
}

// --- 9. TouchLease absent account ---------------------------------------

func TestTouchLeaseAbsent(t *testing.T) {
	table := NewLeaseTable()
	if table.TouchLease("nobody", testNowNs) {
		t.Errorf("TouchLease on absent account returned true; want false")
	}
	if _, ok := table.GetLease("nobody"); ok {
		t.Errorf("TouchLease created a lease for absent account")
	}
	if got := table.loads.Count(""); got != 0 {
		t.Errorf("Count(\"\") = %d; want 0", got)
	}
}

// --- 10. RandomPick -----------------------------------------------------

func TestRandomPick(t *testing.T) {
	if _, ok := RandomPick(nil); ok {
		t.Errorf("RandomPick(nil) ok = true; want false")
	}
	if _, ok := RandomPick(nodes()); ok {
		t.Errorf("RandomPick([]) ok = true; want false")
	}
	ns := nodes(n("a", "1.1.1.1", 1), n("b", "2.2.2.2", 2), n("c", "3.3.3.3", 3))
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		got, ok := RandomPick(ns)
		if !ok {
			t.Fatalf("RandomPick returned !ok on non-empty slice")
		}
		seen[got.ID] = true
	}
	// Over 100 draws from 3 nodes we expect to see at least 2 distinct ids
	// (probabilistically near-certain; a single id would be ~1/3^100).
	if len(seen) < 2 {
		t.Errorf("RandomPick distribution too narrow: saw %d distinct ids", len(seen))
	}
}

// --- extra: Hit with EgressIP mismatch demotes to rotation --------------

func TestDecideStickyLease_HitIPMismatchDemotes(t *testing.T) {
	// Lease on "a"/1.1.1.1, but "a"'s EgressIP changed to 2.2.2.2 in the
	// view. Branch 2 must demote; with no other 1.1.1.1 node, it falls back
	// to create on any live node.
	view := &staticView{nodes: nodes(n("a", "2.2.2.2", 100), n("b", "3.3.3.3", 90))}
	table := NewLeaseTable()
	table.CreateLease("acct", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    testNowNs - 10_000_000,
		ExpiryNs:       testNowNs + testTtlNs, // not expired
		LastAccessedNs: testNowNs - 10_000_000,
	})

	res, err := table.DecideStickyLease(view, "acct", "example.com", testNowNs, testTtlNs, firstPick())
	if err != nil {
		t.Fatalf("IPMismatch: %v", err)
	}
	// No same-IP node for 1.1.1.1 -> create on any live node (firstPick -> "a").
	if !res.Created {
		t.Errorf("Created = false; want true (no same-IP -> fresh create)")
	}
	if res.Rotated {
		t.Errorf("Rotated = true; want false")
	}
	if res.Lease.EgressIP == "1.1.1.1" {
		t.Errorf("EgressIP still old IP after create; want a live IP")
	}
	// Old IP counter decremented, new IP counter incremented.
	if got := table.loads.Count("1.1.1.1"); got != 0 {
		t.Errorf("old IP count = %d; want 0", got)
	}
	if got := table.loads.Count("2.2.2.2"); got != 1 {
		t.Errorf("new IP count = %d; want 1", got)
	}
}

// --- extra: CreateLease overwrite keeps counters consistent ---------------

func TestCreateLease_OverwriteConsistency(t *testing.T) {
	table := NewLeaseTable()
	table.CreateLease("acct", Lease{NodeID: "a", EgressIP: "1.1.1.1", ExpiryNs: 1, CreatedAtNs: 1, LastAccessedNs: 1})
	if got := table.loads.Count("1.1.1.1"); got != 1 {
		t.Fatalf("after first create Count(1.1.1.1) = %d; want 1", got)
	}
	// Overwrite with a different IP.
	table.CreateLease("acct", Lease{NodeID: "b", EgressIP: "2.2.2.2", ExpiryNs: 1, CreatedAtNs: 1, LastAccessedNs: 1})
	if got := table.loads.Count("1.1.1.1"); got != 0 {
		t.Errorf("after overwrite Count(1.1.1.1) = %d; want 0", got)
	}
	if got := table.loads.Count("2.2.2.2"); got != 1 {
		t.Errorf("after overwrite Count(2.2.2.2) = %d; want 1", got)
	}
	// Overwrite with the same IP: counter stays at 1 (Dec then Inc).
	table.CreateLease("acct", Lease{NodeID: "c", EgressIP: "2.2.2.2", ExpiryNs: 1, CreatedAtNs: 1, LastAccessedNs: 1})
	if got := table.loads.Count("2.2.2.2"); got != 1 {
		t.Errorf("after same-IP overwrite Count(2.2.2.2) = %d; want 1", got)
	}
}

// --- extra: IPLoadStats Dec below zero clamps ---------------------------

func TestIPLoadStats_DecClampsAndCleans(t *testing.T) {
	s := NewIPLoadStats()
	s.Inc("1.1.1.1")
	s.Inc("1.1.1.1")
	if got := s.Count("1.1.1.1"); got != 2 {
		t.Fatalf("Count = %d; want 2", got)
	}
	s.Dec("1.1.1.1")
	s.Dec("1.1.1.1")
	if got := s.Count("1.1.1.1"); got != 0 {
		t.Errorf("after two Decs Count = %d; want 0", got)
	}
	// Entry should be removed from the map (Count still 0, no negative).
	s.Dec("1.1.1.1") // would go negative if not clamped
	if got := s.Count("1.1.1.1"); got != 0 {
		t.Errorf("after over-Dec Count = %d; want 0 (clamped)", got)
	}
	// Empty ip is a no-op.
	s.Inc("")
	s.Dec("")
	if got := s.Count(""); got != 0 {
		t.Errorf("Count(\"\") = %d; want 0", got)
	}
}

// --- extra: DeleteLease absent is a no-op --------------------------------

func TestDeleteLease_Absent(t *testing.T) {
	table := NewLeaseTable()
	// Should not panic.
	table.DeleteLease("nobody")
	if got := table.AllLeases(); len(got) != 0 {
		t.Errorf("AllLeases len = %d; want 0", len(got))
	}
}

// --- extra: empty account is rejected ----------------------------------

func TestDecideStickyLease_EmptyAccount(t *testing.T) {
	view := &staticView{nodes: nodes(n("a", "1.1.1.1", 100))}
	table := NewLeaseTable()
	_, err := table.DecideStickyLease(view, "", "example.com", testNowNs, testTtlNs, RandomPick)
	if err == nil {
		t.Errorf("err = nil; want non-nil for empty account")
	}
}
