package entry

import (
	"math/rand"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// Selector picks a node from a slice of candidates. Implementations need not be
// thread-safe in their internal counters because Select is called under the
// per-connection goroutine and round-robin/least-X state is mutex-guarded.
type Selector interface {
	Select(nodes []model.Proxy) (model.Proxy, bool)
}

// NewSelector returns a Selector for the named strategy. Unknown strategies
// fall back to round-robin.
func NewSelector(strategy string) Selector {
	switch strategy {
	case StrategyRandom:
		return &randomSelector{rng: rand.New(rand.NewSource(time.Now().UnixNano()))}
	case StrategyLeastLatency:
		return &leastLatencySelector{}
	case StrategyLeastConnections:
		return &leastConnectionsSelector{}
	case StrategyWeighted:
		return &weightedSelector{rng: rand.New(rand.NewSource(time.Now().UnixNano()))}
	default:
		return &roundRobinSelector{}
	}
}

// --- round-robin -----------------------------------------------------------

type roundRobinSelector struct {
	mu  sync.Mutex
	idx int
}

func (s *roundRobinSelector) Select(nodes []model.Proxy) (model.Proxy, bool) {
	if len(nodes) == 0 {
		return model.Proxy{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	node := nodes[s.idx%len(nodes)]
	s.idx++
	return node, true
}

// --- random ----------------------------------------------------------------

type randomSelector struct {
	mu  sync.Mutex
	rng *rand.Rand
}

func (s *randomSelector) Select(nodes []model.Proxy) (model.Proxy, bool) {
	if len(nodes) == 0 {
		return model.Proxy{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nodes[s.rng.Intn(len(nodes))], true
}

// --- least-latency ---------------------------------------------------------

// leastLatencySelector picks the node with the lowest measured latency. Ties
// break to the first occurrence.
type leastLatencySelector struct{}

func (leastLatencySelector) Select(nodes []model.Proxy) (model.Proxy, bool) {
	if len(nodes) == 0 {
		return model.Proxy{}, false
	}
	best := nodes[0]
	for _, n := range nodes[1:] {
		if n.LatencyMs < best.LatencyMs {
			best = n
		}
	}
	return best, true
}

// --- least-connections ------------------------------------------------------

// leastConnectionsSelector is stateless here; the live connection count is
// maintained by the metrics recorder. A full implementation would query it, but
// the metrics package is injected; the selector instead prefers nodes with the
// lowest FailureCount as a proxy for health. The metrics-backed selection is
// done in the Service when a ConnProvider is available; this selector provides a
// reasonable default.
type leastConnectionsSelector struct{}

func (leastConnectionsSelector) Select(nodes []model.Proxy) (model.Proxy, bool) {
	if len(nodes) == 0 {
		return model.Proxy{}, false
	}
	best := nodes[0]
	for _, n := range nodes[1:] {
		if n.ActiveConnections < best.ActiveConnections {
			best = n
		}
	}
	return best, true
}

// --- weighted --------------------------------------------------------------

// weightedSelector favors lower-latency nodes via an inverse-latency weight.
// Nodes with zero/unknown latency get a small constant weight so they are still
// reachable.
type weightedSelector struct {
	mu  sync.Mutex
	rng *rand.Rand
}

func (s *weightedSelector) Select(nodes []model.Proxy) (model.Proxy, bool) {
	if len(nodes) == 0 {
		return model.Proxy{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0.0
	for i := range nodes {
		total += selectionWeight(&nodes[i])
	}
	pick := s.rng.Float64() * total
	for i := range nodes {
		pick -= selectionWeight(&nodes[i])
		if pick <= 0 {
			return nodes[i], true
		}
	}
	return nodes[len(nodes)-1], true
}

func selectionWeight(n *model.Proxy) float64 {
	w := 1.0
	if n.LatencyMs > 0 {
		w = 1000 / float64(n.LatencyMs)
	}
	if n.SelectionReliability > 0 {
		w *= n.SelectionReliability
	}
	return w
}
