package main

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func BenchmarkEntryCandidates(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("bbolt/pool%d", size), func(b *testing.B) {
			st, err := store.OpenBoltStore(filepath.Join(b.TempDir(), "benchmark.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = st.Close() })
			nodes := make([]model.Proxy, size)
			for i := range nodes {
				nodes[i] = model.Proxy{ID: fmt.Sprintf("node-%05d", i), Scheme: model.SchemeHTTP, Enabled: true, Alive: i%10 == 0, LastCheck: time.Now()}
			}
			ctx := context.Background()
			if err := st.BulkSave(ctx, nodes); err != nil {
				b.Fatal(err)
			}
			source := &storeNodeSource{st: st}
			if _, err := source.HealthyNodes(ctx); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if got, err := source.HealthyNodes(ctx); err != nil || len(got) != size/10 {
					b.Fatalf("candidates=%d, err=%v", len(got), err)
				}
			}
		})
	}
}
