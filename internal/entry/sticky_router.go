package entry

import (
	"context"
	"math/rand"
	"net"

	"github.com/Stargazing-Studio/Astroxy/internal/latency"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/routing"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
)

// entryNodeView adapts the entry layer's NodeSource to the sticky package's
// NodeView interface. It snapshots healthy nodes once and answers NodeByID
// lookups against that snapshot, so a single decision call sees a consistent
// view even if the live set changes underneath.
//
// The snapshot is built eagerly in the constructor; sticky.DecideStickyLease
// calls LiveNodes once and NodeByID zero-or-one times per decision, so an
// eager snapshot is cheaper than re-querying the source on each call.
type entryNodeView struct {
	nodes []sticky.Node
	byID  map[string]sticky.Node
}

// newEntryNodeView builds an entryNodeView from src's current healthy node
// snapshot. An empty list is not an error; the sticky layer surfaces
// ErrNoLiveNodes when DecideStickyLease has nothing to pick from.
func newEntryNodeView(ctx context.Context, src NodeSource) (entryNodeView, error) {
	proxies, err := src.HealthyNodes(ctx)
	if err != nil {
		return entryNodeView{}, err
	}
	return newEntryNodeViewFromProxies(proxies), nil
}

// newEntryNodeViewFromProxies builds an entryNodeView from an already-fetched
// slice of proxies. handleConnection reuses the nodes it already pulled
// through the healthy+enabled path instead of calling newEntryNodeView, which
// would re-issue HealthyNodes and bypass the filter a second time (the sticky
// decision must see the same filtered snapshot the default selection path
// would have used).
func newEntryNodeViewFromProxies(proxies []model.Proxy) entryNodeView {
	nodes := make([]sticky.Node, len(proxies))
	byID := make(map[string]sticky.Node, len(proxies))
	for i, p := range proxies {
		n := proxyToStickyNode(p)
		nodes[i] = n
		byID[n.ID] = n
	}
	return entryNodeView{nodes: nodes, byID: byID}
}

// LiveNodes returns the snapshot taken at construction time.
func (v entryNodeView) LiveNodes() []sticky.Node { return v.nodes }

// NodeByID looks up a node in the snapshot by its ID.
func (v entryNodeView) NodeByID(id string) (sticky.Node, bool) {
	n, ok := v.byID[id]
	return n, ok
}

// proxyToStickyNode converts a model.Proxy to a sticky.Node, carrying the
// fields the sticky kernel consumes (ID, EgressIP, LatencyMs).
func proxyToStickyNode(p model.Proxy) sticky.Node {
	return sticky.Node{ID: p.ID, EgressIP: p.EgressIP, LatencyMs: p.LatencyMs, Reliability: p.SelectionReliability}
}

// proxyToRoutingNode converts a model.Proxy to a routing.Node for direct use
// in P2C scoring outside the sticky kernel (e.g. a rule-pinned selection
// path). The sticky.Node and routing.Node structs are structurally identical
// but live in separate packages.
func proxyToRoutingNode(p model.Proxy) routing.Node {
	return routing.Node{ID: p.ID, EgressIP: p.EgressIP, LatencyMs: p.LatencyMs, Reliability: p.SelectionReliability}
}

// stickyNodeToRouting converts a sticky.Node to a routing.Node. The two
// structs are structurally identical but live in separate packages, so a
// direct assignment is not possible.
func stickyNodeToRouting(n sticky.Node) routing.Node {
	return routing.Node{ID: n.ID, EgressIP: n.EgressIP, LatencyMs: n.LatencyMs, Reliability: n.Reliability}
}

// stickyLoadAsRouting adapts a sticky.LoadStats to routing.LoadStats. The two
// interfaces are structurally identical (both expose Count(egressIP) int64)
// but live in separate packages, so a direct assignment is not possible. The
// adapter is a zero-cost wrapper.
type stickyLoadAsRouting struct{ inner sticky.LoadStats }

// Count delegates to the wrapped sticky.LoadStats.
func (a stickyLoadAsRouting) Count(egressIP string) int64 { return a.inner.Count(egressIP) }

// wrapP2C returns a sticky.P2CPicker that delegates to routing.P2C. The
// closure captures the per-decision targetDomain, the shared global latency
// table, the IP-load stats, the scoring strategy, and a monotonic timestamp
// so the sticky kernel (which knows nothing about routing) can invoke P2C
// scoring through the injected P2CPicker callback.
//
// *latency.Table satisfies routing.LatencyLookup directly (its Lookup,
// AverageAuthority and AverageComparableAuthorities signatures match), so
// lat is passed straight through to routing.P2C — there is exactly one
// global latency table shared by all nodes, matching the LatencyLookup
// signature that has no node dimension.
//
// rng is the *rand.Rand to use for P2C draws; nil falls back to the package
// global inside routing.P2C. The entry integration layer owns rng lifetime.
func wrapP2C(targetDomain string, lat *latency.Table, load routing.LoadStats, strategy routing.Strategy, nowNs int64, rng *rand.Rand) sticky.P2CPicker {
	return func(nodes []sticky.Node) (sticky.Node, bool) {
		rnodes := make([]routing.Node, len(nodes))
		for i, n := range nodes {
			rnodes[i] = stickyNodeToRouting(n)
		}
		picked, ok := routing.P2C(rnodes, targetDomain, lat, load, strategy, nowNs, rng)
		if !ok {
			return sticky.Node{}, false
		}
		return sticky.Node{ID: picked.ID, EgressIP: picked.EgressIP, LatencyMs: picked.LatencyMs}, ok
	}
}

// routingStrategy maps the entry config's load_balance_strategy string to the
// routing.Strategy enum used by P2C scoring. Empty and unknown values resolve
// to StrategyBalanced (the Resin default) — matching the config Validate
// layer, which only allows "", "balanced", "prefer-low-latency",
// "prefer-idle-ip".
func routingStrategy(s string) routing.Strategy {
	switch s {
	case "prefer-low-latency":
		return routing.StrategyPreferLowLatency
	case "prefer-idle-ip":
		return routing.StrategyPreferIdleIP
	default:
		return routing.StrategyBalanced
	}
}

// targetDomainForLatency extracts the host part of target and returns it for
// latency-table keying. The latency table normalizes to eTLD+1 internally, so
// passing the bare host keeps IP-literal targets (no domain) distinguishable
// — callers skip recording/scoring when this returns "". An unparseable
// target (no port) is treated as host-only so the caller still gets a domain.
func targetDomainForLatency(target string) string {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return target
	}
	return host
}
