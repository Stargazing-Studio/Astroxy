package entry

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
)

// End-to-end sticky behavior tests verifying the three acceptance criteria from
// docs/RESIN_BORROW_NOTES.md §3 line 155:
//   1. Same account multiple requests keep a stable egress IP (lease hit).
//   2. Node failure triggers same-IP rotation (NodeID changes, EgressIP unchanged).
//   3. TTL expiry triggers reselection (may change IP).
//
// These tests exercise the sticky state machine through the entry layer's
// newEntryNodeViewFromProxies adapter (the same path service.go uses) and inject
// deterministic sticky.P2CPicker funcs so the outcomes are reproducible without
// touching routing.P2C's randomized draws. No network, disk, or sleep is used;
// all timestamps are fixed int64 nanosecond values.

// Fixed "now" anchors for deterministic tests (nanoseconds).
const (
	e2eT0       int64 = 1_000_000_000           // T0 = 1e9 ns (1s epoch)
	e2eTTL      int64 = int64(300 * time.Second) // 300s lease TTL
	e2eT0Plus1s int64 = e2eT0 + int64(1*time.Second)
	e2eT0Plus60s int64 = e2eT0 + int64(60*time.Second)
	e2eT0Plus301s int64 = e2eT0 + int64(301*time.Second) // > TTL → expired
)

// px builds a model.Proxy carrying only the fields proxyToStickyNode forwards
// into the sticky kernel (ID, EgressIP, LatencyMs). The other model.Proxy
// fields are irrelevant to the sticky decision because the view is built from
// already-filtered healthy nodes and proxyToStickyNode ignores them.
func px(id, ip string, lat int) model.Proxy {
	return model.Proxy{ID: id, EgressIP: ip, LatencyMs: lat}
}

// pickFirst is a deterministic sticky.P2CPicker that always returns the first
// candidate. The sticky kernel passes the already-filtered same-IP candidate
// slice to the picker during rotation, so pickFirst deterministically selects
// the first same-IP node.
func pickFirst() sticky.P2CPicker {
	return func(ns []sticky.Node) (sticky.Node, bool) {
		if len(ns) == 0 {
			return sticky.Node{}, false
		}
		return ns[0], true
	}
}

// pickID is a deterministic sticky.P2CPicker that returns the candidate whose ID
// matches id. Used to force a specific node during the initial create step so
// the test does not depend on P2C's randomized draws.
func pickID(id string) sticky.P2CPicker {
	return func(ns []sticky.Node) (sticky.Node, bool) {
		for _, n := range ns {
			if n.ID == id {
				return n, true
			}
		}
		return sticky.Node{}, false
	}
}

// --- A. Same account, multiple requests, stable egress IP -------------------

func TestStickyE2E_SameAccountStableEgressIP(t *testing.T) {
	table := sticky.NewLeaseTable()
	view := newEntryNodeViewFromProxies([]model.Proxy{
		px("n1", "1.1.1.1", 100),
		px("n2", "2.2.2.2", 200),
		px("n3", "3.3.3.3", 300),
	})

	t.Run("first request creates lease on n1", func(t *testing.T) {
		r, err := table.DecideStickyLease(view, "alice", "example.com", e2eT0, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		assert.True(t, r.Created, "first request should create a lease")
		assert.False(t, r.Hit)
		assert.False(t, r.Rotated)
		assert.Equal(t, "n1", r.Lease.NodeID)
		assert.Equal(t, "1.1.1.1", r.Lease.EgressIP)
	})

	t.Run("second request hits same lease", func(t *testing.T) {
		r, err := table.DecideStickyLease(view, "alice", "example.com", e2eT0Plus1s, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		assert.True(t, r.Hit, "second request should hit the existing lease")
		assert.False(t, r.Created)
		assert.False(t, r.Rotated)
		assert.Equal(t, "n1", r.Lease.NodeID)
		assert.Equal(t, "1.1.1.1", r.Lease.EgressIP)
	})

	t.Run("third request still hits same lease and IP", func(t *testing.T) {
		r, err := table.DecideStickyLease(view, "alice", "example.com", e2eT0Plus60s, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		assert.True(t, r.Hit, "third request should still hit")
		assert.False(t, r.Created)
		assert.False(t, r.Rotated)
		assert.Equal(t, "n1", r.Lease.NodeID)
		assert.Equal(t, "1.1.1.1", r.Lease.EgressIP)
	})

	// Cross-check: the stored lease is readable and unchanged.
	l, ok := table.GetLease("alice")
	require.True(t, ok)
	assert.Equal(t, "n1", l.NodeID)
	assert.Equal(t, "1.1.1.1", l.EgressIP)
}

// --- B. Node failure triggers same-IP rotation -------------------------------

func TestStickyE2E_NodeFailureSameIPRotation(t *testing.T) {
	table := sticky.NewLeaseTable()

	t.Run("create lease on n1 (IP 1.1.1.1)", func(t *testing.T) {
		view := newEntryNodeViewFromProxies([]model.Proxy{
			px("n1", "1.1.1.1", 100),
			px("n2", "1.1.1.1", 120),
			px("n3", "2.2.2.2", 200),
			px("n4", "3.3.3.3", 300),
		})
		r, err := table.DecideStickyLease(view, "bob", "example.com", e2eT0, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		require.True(t, r.Created)
		assert.Equal(t, "n1", r.Lease.NodeID)
		assert.Equal(t, "1.1.1.1", r.Lease.EgressIP)
	})

	t.Run("n1 fails rotate to same-IP node n2", func(t *testing.T) {
		// n1 removed from the view (failed/disabled). The lease is not expired
		// (ExpiryNs = e2eT0 + e2eTTL > e2eT0Plus1s), so branch 2 runs; n1 is
		// gone → demote to same-IP rotation. The only remaining 1.1.1.1 node is
		// n2, so the picker selects n2.
		view := newEntryNodeViewFromProxies([]model.Proxy{
			px("n2", "1.1.1.1", 120),
			px("n3", "2.2.2.2", 200),
			px("n4", "3.3.3.3", 300),
		})
		r, err := table.DecideStickyLease(view, "bob", "example.com", e2eT0Plus1s, e2eTTL, pickFirst())
		require.NoError(t, err)
		assert.True(t, r.Rotated, "node failure should trigger same-IP rotation")
		assert.False(t, r.Created)
		assert.False(t, r.Hit)
		assert.Equal(t, "1.1.1.1", r.Lease.EgressIP, "EgressIP must be unchanged by same-IP rotation")
		assert.Equal(t, "n2", r.Lease.NodeID, "NodeID should rotate to the same-IP sibling")
	})
}

// --- C. Same-IP rotation falls back to create when no same-IP node -----------

func TestStickyE2E_SameIPRotationFallsBackToCreateWhenNoSameIPNode(t *testing.T) {
	table := sticky.NewLeaseTable()

	t.Run("create lease on n1 (IP 1.1.1.1)", func(t *testing.T) {
		view := newEntryNodeViewFromProxies([]model.Proxy{
			px("n1", "1.1.1.1", 100),
			px("n2", "1.1.1.1", 120),
			px("n3", "2.2.2.2", 200),
			px("n4", "3.3.3.3", 300),
		})
		r, err := table.DecideStickyLease(view, "bob", "example.com", e2eT0, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		require.True(t, r.Created)
		assert.Equal(t, "1.1.1.1", r.Lease.EgressIP)
	})

	t.Run("all same-IP nodes fail falls back to fresh create", func(t *testing.T) {
		// Both n1 and n2 (the only 1.1.1.1 nodes) are gone. The lease is not
		// expired, so branch 2 demotes; no same-IP node is available, so
		// tryLeaseSameIPRotationLocked falls back to createLeaseLocked on any
		// live node. pickFirst over {n3, n4} → n3.
		view := newEntryNodeViewFromProxies([]model.Proxy{
			px("n3", "2.2.2.2", 200),
			px("n4", "3.3.3.3", 300),
		})
		r, err := table.DecideStickyLease(view, "bob", "example.com", e2eT0Plus1s, e2eTTL, pickFirst())
		require.NoError(t, err)
		assert.True(t, r.Created, "no same-IP node → should create a fresh lease")
		assert.False(t, r.Rotated)
		assert.False(t, r.Hit)
		assert.NotEqual(t, "1.1.1.1", r.Lease.EgressIP, "EgressIP must change when there is no same-IP node")
		assert.Equal(t, "n3", r.Lease.NodeID)
		assert.Equal(t, "2.2.2.2", r.Lease.EgressIP)
	})
}

// --- D. TTL expiry triggers reselection --------------------------------------

func TestStickyE2E_TTLExpiryReselect(t *testing.T) {

	t.Run("expiry with original node live rotates same IP", func(t *testing.T) {
		table := sticky.NewLeaseTable()
		view := newEntryNodeViewFromProxies([]model.Proxy{
			px("n1", "1.1.1.1", 100),
			px("n2", "2.2.2.2", 200),
		})
		// Create at T0 on n1.
		r1, err := table.DecideStickyLease(view, "carol", "example.com", e2eT0, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		require.True(t, r1.Created)
		assert.Equal(t, "n1", r1.Lease.NodeID)
		assert.Equal(t, "1.1.1.1", r1.Lease.EgressIP)

		// At T0+301s the lease is expired (TTL=300s). n1 is still live, so
		// branch 3 runs tryLeaseSameIPRotationLocked: the same-IP set is {n1},
		// the picker returns n1, and the lease is rotated (renewed) keeping
		// 1.1.1.1.
		r2, err := table.DecideStickyLease(view, "carol", "example.com", e2eT0Plus301s, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		assert.True(t, r2.Rotated, "expiry with a live same-IP node should rotate, not create")
		assert.False(t, r2.Created)
		assert.False(t, r2.Hit)
		assert.Equal(t, "1.1.1.1", r2.Lease.EgressIP, "same-IP rotation must keep the egress IP")
		assert.Equal(t, "n1", r2.Lease.NodeID)
	})

	t.Run("expiry with original node removed falls back to create", func(t *testing.T) {
		table := sticky.NewLeaseTable()
		viewFull := newEntryNodeViewFromProxies([]model.Proxy{
			px("n1", "1.1.1.1", 100),
			px("n2", "2.2.2.2", 200),
		})
		// Create at T0 on n1.
		r1, err := table.DecideStickyLease(viewFull, "carol", "example.com", e2eT0, e2eTTL, pickID("n1"))
		require.NoError(t, err)
		require.True(t, r1.Created)
		assert.Equal(t, "1.1.1.1", r1.Lease.EgressIP)

		// At T0+301s the lease is expired and n1 has been removed. No same-IP
		// node for 1.1.1.1 is available, so the rotation falls back to a fresh
		// create on any live node. pickFirst over {n2} → n2 (2.2.2.2).
		viewNoN1 := newEntryNodeViewFromProxies([]model.Proxy{
			px("n2", "2.2.2.2", 200),
		})
		r2, err := table.DecideStickyLease(viewNoN1, "carol", "example.com", e2eT0Plus301s, e2eTTL, pickFirst())
		require.NoError(t, err)
		assert.True(t, r2.Created, "expiry with no same-IP node should create a fresh lease")
		assert.False(t, r2.Rotated)
		assert.False(t, r2.Hit)
		assert.Equal(t, "2.2.2.2", r2.Lease.EgressIP, "EgressIP may change when no same-IP node survives")
		assert.Equal(t, "n2", r2.Lease.NodeID)
	})
}
