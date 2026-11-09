package scheduler

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func BenchmarkSaveFetched(b *testing.B) {
	for _, driver := range []string{"bbolt", "sqlite"} {
		for _, size := range []int{1000, 10000} {
			for _, batch := range []int{50, 1000} {
				b.Run(fmt.Sprintf("%s/pool%d/batch%d", driver, size, batch), func(b *testing.B) {
					path := filepath.Join(b.TempDir(), "benchmark.db")
					var st store.Store
					var err error
					if driver == "bbolt" {
						st, err = store.OpenBoltStore(path)
					} else {
						st, err = store.OpenSQLStore(driver, path)
					}
					if err != nil {
						b.Fatal(err)
					}
					b.Cleanup(func() { _ = st.Close() })
					ctx := context.Background()
					if err := st.SaveSource(ctx, store.Source{ID: "source", Name: "benchmark", Enabled: true}); err != nil {
						b.Fatal(err)
					}
					nodes := make([]model.Proxy, size)
					for i := range nodes {
						nodes[i] = model.Proxy{Host: fmt.Sprintf("node-%d.example", i), Port: 8080, Scheme: model.SchemeHTTP, SourceID: "source", Source: "benchmark", Enabled: true}
						nodes[i].ID = model.ProxyIdentity(nodes[i])
					}
					if err := st.BulkSave(ctx, nodes); err != nil {
						b.Fatal(err)
					}
					s := New(nil, &fakeChecker{}, st, Config{}, WithSourceStore(st))
					fresh := append([]model.Proxy(nil), nodes[:batch]...)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if err := s.saveFetched(ctx, fresh); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}
