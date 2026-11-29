package entry

import (
	"context"
	"fmt"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func BenchmarkClientCandidateFilter(b *testing.B) {
	nodes := make([]model.Proxy, 1000)
	for i := range nodes {
		nodes[i] = model.Proxy{ID: fmt.Sprint(i), Country: "JP", EgressIP: "1.1.1.1"}
	}
	for _, policy := range []bool{false, true} {
		b.Run(fmt.Sprint(policy), func(b *testing.B) {
			cfg := Config{APIKeys: []APIKey{{ID: "a", Name: "alice", Key: "key"}}}
			if policy {
				cfg.APIKeys[0].Policy = &config.ClientPolicy{Selection: model.SelectionSpec{Version: 1, Countries: []string{"JP"}}}
			}
			s := New(cfg, &stubSource{nodes: nodes})
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				s.clientCandidates(context.Background(), nodes, "alice")
			}
		})
	}
}
