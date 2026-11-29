// Package routing implements Power-of-Two-Choices (P2C) scoring routing.
//
// This is a pure-stdlib port of Resin's internal/routing/random.go. From a
// snapshot of candidate nodes, P2C randomly draws two, scores each, and
// returns the lower score (low score wins). The score blends a latency
// component (per-target-domain, falling back through three levels) with an
// IP-load component (active lease count per egress IP).
//
// Decoupling: this package does NOT import internal/sticky or
// internal/latency. It defines local duck-typed interfaces (LatencyLookup,
// LoadStats) and a local Node snapshot. The integration stage binds real
// implementations (or thin adapters) — the signatures are shaped to match
// sticky.IPLoadStats and latency.Table so those types can satisfy these
// interfaces directly when wired up.
//
// Scoring summary (low score wins):
//   - StrategyPreferLowLatency : score = latency
//   - StrategyPreferIdleIP      : score = IP load (leaseCount)
//   - StrategyBalanced          : score = (leaseCount + 1) * latency
//
// Latency resolves through three levels: target-domain record →
// AverageAuthority → node global (LatencyMs) → fallbackPenalty.
package routing

import "math/rand"

// fallbackPenalty is the synthetic latency used when a node has no latency
// record at any level. A real zero would make Balanced scores collapse to 0
// and let unknown-latency nodes always win, which is undesirable. Using a
// large penalty pushes unknown-latency nodes to the back unless both draw the
// same penalty (then P2C falls back to random tie-break).
const fallbackPenalty = 10000

// Node is a snapshot of a candidate node for scoring.
//
// It carries the minimum state P2C needs: a stable ID, the egress IP used to
// look up per-IP load, and a global liveness-probe latency used as the final
// fallback when no per-domain latency is known.
type Node struct {
	Reliability float64
	ID          string
	EgressIP    string
	LatencyMs   int // global liveness-probe latency (fallback)
}

// LatencyLookup is the per-target-domain latency query, bound at integration
// time to latency.Table (or an adapter). All methods must be safe to call
// concurrently with recording.
type LatencyLookup interface {
	// Lookup returns the per-domain latency for this node in ms and true if a
	// recent record exists. nowNs is a monotonic-clock nanosecond (matching
	// the integration-side TD-EWMA decay window).
	Lookup(domain string, nowNs int64) (int, bool)
	// LookupForNode returns the per-node, per-domain latency in ms. This is the
	// node dimension that makes latency-aware routing meaningful: without it
	// every candidate for a domain reads the same node-less value and
	// prefer-low-latency degenerates to random. ok=false means no recent
	// per-node sample, and the caller falls back through Lookup /
	// AverageAuthority / the node's global latency.
	LookupForNode(nodeID, egressIP, domain string, nowNs int64) (int, bool)
	// AverageAuthority returns the average latency over authority domains
	// (gstatic/google/cloudflare/github) — a stable baseline used when a
	// specific target domain is unknown.
	AverageAuthority() int
	// AverageComparableAuthorities returns a shared authority baseline to use
	// when comparing two nodes whose per-target records are missing. The
	// simplified implementation returns AverageAuthority(); it is kept on the
	// interface so an integration-side adapter can supply a real
	// eTLD+1-aware value.
	AverageComparableAuthorities(a, b string, nowNs int64) int
}

// LoadStats reports the active lease count per egress IP, bound at
// integration time to sticky.IPLoadStats.
type LoadStats interface {
	Count(egressIP string) int64
}

// Strategy selects the scoring formula. Low score wins.
type Strategy int

const (
	// StrategyPreferLowLatency scores by latency only.
	StrategyPreferLowLatency Strategy = iota
	// StrategyPreferIdleIP scores by IP load (active lease count) only.
	StrategyPreferIdleIP
	// StrategyBalanced is the Resin default: (leaseCount + 1) * latency. The
	// +1 prevents a zero-latency node from collapsing the product to 0 and
	// losing all discrimination.
	StrategyBalanced
)

// P2C draws two distinct nodes at random from nodes, scores each under the
// chosen strategy, and returns the lower-scoring node. Ties break randomly.
//
// Behavior:
//   - len(nodes) == 0 → returns ok=false.
//   - len(nodes) == 1 → returns that single node (P2C needs at least two).
//   - rng == nil → falls back to the package-level math/rand global
//     (concurrency-safe under Go 1.20+). Deterministic tests should always
//     inject a non-nil rng via rand.New(rand.NewSource(seed)).
//
// P2C is O(1) in the candidate count — cheaper than scanning/sorting the
// whole live set on every connection.
func P2C(nodes []Node, targetDomain string, lat LatencyLookup, load LoadStats, strategy Strategy, nowNs int64, rng *rand.Rand) (Node, bool) {
	if len(nodes) == 0 {
		return Node{}, false
	}
	if len(nodes) == 1 {
		return nodes[0], true
	}

	r := rng
	if r == nil {
		// Fall back to the package-level math/rand functions, which are
		// concurrency-safe under Go 1.20+. Deterministic tests should
		// inject a seeded rng via rand.New(rand.NewSource(seed)) rather
		// than relying on the global — the global is auto-seeded and
		// non-deterministic across process starts.
		i := rand.Intn(len(nodes))
		j := rand.Intn(len(nodes) - 1)
		if j >= i {
			j++
		}
		a, b := nodes[i], nodes[j]
		sa := calculateScore(a, targetDomain, lat, load, strategy, nowNs)
		sb := calculateScore(b, targetDomain, lat, load, strategy, nowNs)
		if sa < sb {
			return a, true
		}
		if sb < sa {
			return b, true
		}
		if rand.Intn(2) == 0 {
			return a, true
		}
		return b, true
	}

	// Draw two distinct indices.
	i := r.Intn(len(nodes))
	j := r.Intn(len(nodes) - 1)
	if j >= i {
		j++ // collapse the two equal-index cases to the next slot
	}

	a := nodes[i]
	b := nodes[j]

	sa := calculateScore(a, targetDomain, lat, load, strategy, nowNs)
	sb := calculateScore(b, targetDomain, lat, load, strategy, nowNs)

	if sa < sb {
		return a, true
	}
	if sb < sa {
		return b, true
	}
	// Tie: pick one at random.
	if r.Intn(2) == 0 {
		return a, true
	}
	return b, true
}

// calculateScore returns a node's score under the given strategy. Lower is
// better. The latency component is resolved via resolveLatency (three-level
// fallback), and the IP-load component is load.Count(EgressIP) (0 when load
// is nil).
func calculateScore(n Node, targetDomain string, lat LatencyLookup, load LoadStats, strategy Strategy, nowNs int64) float64 {
	latency := resolveLatency(n, targetDomain, lat, nowNs)
	if n.Reliability > 0 && n.Reliability < 1 {
		latency = int(float64(latency) / n.Reliability)
	}

	var ipLoad float64
	if load != nil {
		ipLoad = float64(load.Count(n.EgressIP))
	}

	switch strategy {
	case StrategyPreferLowLatency:
		return float64(latency)
	case StrategyPreferIdleIP:
		return ipLoad
	case StrategyBalanced:
		// Resin default. +1 guards against latency==0 making the product
		// collapse to 0 (losing discrimination). Even with the
		// fallbackPenalty guard in resolveLatency, the +1 keeps idle-vs-busy
		// at the same latency distinguishable.
		return (ipLoad + 1) * float64(latency)
	default:
		// Unknown strategy falls back to Balanced semantics — the Resin
		// default — rather than silently returning 0 (which would always
		// win and mask misconfiguration).
		return (ipLoad + 1) * float64(latency)
	}
}

// resolveLatency resolves a node's latency for scoring through a fallback
// chain, mirroring Resin's compareLatencies:
//  0. targetDomain != "" and lat.LookupForNode(node, ip, domain) has a record
//     → use it. This per-node sample is what distinguishes candidates.
//  1. targetDomain != "" and lat.Lookup(targetDomain, nowNs) has a record →
//     use it.
//  2. Otherwise use lat.AverageAuthority() if > 0.
//  3. Otherwise fall back to the node's global liveness latency (n.LatencyMs).
//  4. Still 0 → fallbackPenalty (so an unknown-latency node does not always
//     win).
//
// When lat is nil, steps 0-2 are skipped and we go straight to n.LatencyMs →
// fallbackPenalty.
func resolveLatency(n Node, targetDomain string, lat LatencyLookup, nowNs int64) int {
	if lat != nil && targetDomain != "" {
		if n.ID != "" {
			if v, ok := lat.LookupForNode(n.ID, n.EgressIP, targetDomain, nowNs); ok && v > 0 {
				return v
			}
		}
		if v, ok := lat.Lookup(targetDomain, nowNs); ok && v > 0 {
			return v
		}
	}
	if lat != nil {
		if avg := lat.AverageAuthority(); avg > 0 {
			return avg
		}
	}
	if n.LatencyMs > 0 {
		return n.LatencyMs
	}
	return fallbackPenalty
}

// compareLatencies compares two nodes' latencies for the same target domain
// through a three-level hierarchy, mirroring Resin's compareLatencies. This
// is used by the same-IP rotation path (picking the lowest-latency candidate
// sharing an egress IP), not by P2C scoring itself.
//
// Returns -1 if a is lower, 1 if b is lower, 0 on a tie.
//
//  1. If both nodes have a per-target-domain record → compare those.
//  2. Otherwise compare via AverageComparableAuthorities (simplified to
//     AverageAuthority).
//  3. Otherwise compare the nodes' global liveness latencies (n.LatencyMs),
//     with 0 treated as fallbackPenalty to avoid an unknown-latency node
//     beating a known one.
func compareLatencies(a, b Node, targetDomain string, lat LatencyLookup, nowNs int64) int {
	// Level 1: both have a per-node per-target-domain record.
	if lat != nil && targetDomain != "" {
		va, oka := lat.LookupForNode(a.ID, a.EgressIP, targetDomain, nowNs)
		vb, okb := lat.LookupForNode(b.ID, b.EgressIP, targetDomain, nowNs)
		if oka && okb {
			return cmpInt(va, vb)
		}
		// Fall back to the node-less domain record (both nodes read the same
		// value, so this level only produces a tie).
		va, oka = lat.Lookup(targetDomain, nowNs)
		vb, okb = lat.Lookup(targetDomain, nowNs)
		if oka && okb {
			return cmpInt(va, vb)
		}
	}

	// Level 2: authority average. Use AverageComparableAuthorities when
	// available (it may return a shared baseline); the simplified local
	// implementation just returns AverageAuthority(). Treat 0 as "no data".
	var aa, ab int
	if lat != nil {
		aa = lat.AverageComparableAuthorities(a.EgressIP, b.EgressIP, nowNs)
		ab = aa // shared baseline — comparing equal means a tie at this level
	}
	if aa > 0 {
		// Both nodes compare against the same authority baseline, so this
		// level only produces a tie. Fall through to the global probe.
		_ = ab
	}

	// Level 3: global liveness latency, 0 → fallbackPenalty.
	la := a.LatencyMs
	if la == 0 {
		la = fallbackPenalty
	}
	lb := b.LatencyMs
	if lb == 0 {
		lb = fallbackPenalty
	}
	return cmpInt(la, lb)
}

// cmpInt is a tiny -1/0/1 comparator for ints.
func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
