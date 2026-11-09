package checker

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func BenchmarkCheckQueue(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("nodes%d", size), func(b *testing.B) {
			c := New(10, 1, "http://target", 1024, WithDialer(&stubDialer{}),
				WithProber(probeFunc(func(context.Context, model.Proxy, string, time.Duration) (Result, error) {
					return Result{StatusCode: http.StatusNoContent}, nil
				})))
			nodes := make([]model.Proxy, size)
			for i := range nodes {
				nodes[i] = mkProxy(fmt.Sprintf("node-%d.example", i), 80, model.SchemeHTTP)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if got := c.Check(context.Background(), nodes); len(got) != size {
					b.Fatalf("checked %d nodes, want %d", len(got), size)
				}
			}
		})
	}
}
