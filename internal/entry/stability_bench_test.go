package entry

import (
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"testing"
)

func BenchmarkWeightedSelection1000(b *testing.B) {
	nodes := make([]model.Proxy, 1000)
	for i := range nodes {
		nodes[i] = model.Proxy{ID: fmt.Sprint(i), LatencyMs: 20 + i%200}
	}
	selector := NewSelector(StrategyWeighted)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		selector.Select(nodes)
	}
}
