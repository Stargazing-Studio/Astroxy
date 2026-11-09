package entry

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type persistedBenchmarkNodes struct{ store.Store }

func (s persistedBenchmarkNodes) HealthyNodes(ctx context.Context) ([]model.Proxy, error) {
	return s.List(ctx, store.Filter{Status: "healthy"})
}

func (s persistedBenchmarkNodes) NodeByID(ctx context.Context, id string) (model.Proxy, error) {
	return s.Get(ctx, id)
}

type httpBenchmarkConn struct {
	fakeConn
	request *bytes.Reader
}

func (c *httpBenchmarkConn) Read(p []byte) (int, error) { return c.request.Read(p) }

func BenchmarkHTTPPoolConnection(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("pool%d", size), func(b *testing.B) {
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
			s := New(Config{}, persistedBenchmarkNodes{st}, WithForwarder(&stubForwarder{}), WithRecorder(metrics.New(0)))
			request := []byte("CONNECT 8.8.8.8:443 HTTP/1.1\r\nHost: 8.8.8.8:443\r\n\r\n")
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				s.serveHTTPConn(ctx, &httpBenchmarkConn{request: bytes.NewReader(request)})
			}
		})
	}
}
