package sticky

import "math/rand"

// P2CPicker selects one Node from a slice of candidates. The real
// implementation (routing.P2C, Power-of-Two-Choices) is injected by the
// integration layer. This package does not implement P2C itself; it provides
// only the RandomPick fallback for tests and default behavior.
//
// The slice passed to pick is never empty; callers handle the empty case
// before calling. ok=false means the picker could not choose (treated by the
// caller as "no live nodes").
type P2CPicker func(nodes []Node) (Node, bool)

// RandomPick is a P2CPicker that selects one node uniformly at random from the
// slice. It is the fallback used when no P2C scorer is injected. An empty slice
// returns ok=false. RandomPick uses the global math/rand source, which is
// concurrency-safe and auto-seeded as of Go 1.20+.
//
// The targetDomain argument that decideStickyLease receives is ignored here;
// the real P2C scorer uses it for per-domain latency comparison.
func RandomPick(nodes []Node) (Node, bool) {
	if len(nodes) == 0 {
		return Node{}, false
	}
	return nodes[rand.Intn(len(nodes))], true
}
