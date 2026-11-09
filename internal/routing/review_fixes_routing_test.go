package routing

import "testing"

// R23: latency scoring must use the per-node per-domain record, so two
// candidates for the same domain are distinguished instead of both reading the
// same node-less value (which degenerated prefer-low-latency to random).
func TestReviewResolveLatencyUsesNodeDimension(t *testing.T) {
	lat := &fakeLatency{
		byNode: map[string]map[string]int{
			"a": {"example.com": 20},
			"b": {"example.com": 400},
		},
	}

	sa := calculateScore(nodeA, "example.com", lat, nil, StrategyPreferLowLatency, 0)
	sb := calculateScore(nodeB, "example.com", lat, nil, StrategyPreferLowLatency, 0)
	if sa != 20 || sb != 400 {
		t.Fatalf("per-node latency not used: got a=%v b=%v, want 20/400", sa, sb)
	}

	// P2C must always pick the lower-latency node regardless of draw order.
	for seed := int64(0); seed < 16; seed++ {
		picked, ok := P2C([]Node{nodeA, nodeB}, "example.com", lat, nil, StrategyPreferLowLatency, 0, fixedRng(seed))
		if !ok || picked.ID != "a" {
			t.Fatalf("seed %d: want a (20ms), got %q ok=%v", seed, picked.ID, ok)
		}
	}
}
