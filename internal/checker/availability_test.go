package checker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

type probeFunc func(context.Context, model.Proxy, string, time.Duration) (Result, error)

func (f probeFunc) Probe(ctx context.Context, p model.Proxy, target string, timeout time.Duration) (Result, error) {
	return f(ctx, p, target, timeout)
}

func TestFallbackHasIndependentTimeout(t *testing.T) {
	var targets []string
	probe := probeFunc(func(ctx context.Context, _ model.Proxy, target string, _ time.Duration) (Result, error) {
		targets = append(targets, target)
		if target == "http://primary" {
			<-ctx.Done()
			return Result{}, ctx.Err()
		}
		require.NoError(t, ctx.Err())
		return Result{LatencyMs: 12, Headers: http.Header{}}, nil
	})
	c := New(1, 1, "http://primary", 1024,
		WithDialer(&stubDialer{}), WithProber(probe), WithMeasurer(&stubDoer{}),
		WithProbeTimeout(20*time.Millisecond), WithSpeedtestFallbacks([]string{"http://backup"}))
	out := c.Check(context.Background(), []model.Proxy{mkProxy("node", 80, model.SchemeHTTP)})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive)
	assert.Equal(t, []string{"http://primary", "http://backup"}, targets)
}

func TestCancelledProbeDoesNotWriteHealth(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	probe := probeFunc(func(ctx context.Context, _ model.Proxy, _ string, _ time.Duration) (Result, error) {
		cancel()
		return Result{}, ctx.Err()
	})
	c := New(1, 1, "http://primary", 1024, WithDialer(&stubDialer{}), WithProber(probe))
	p := mkProxy("node", 80, model.SchemeHTTP)
	p.Alive, p.LastCheck = true, time.Now().Add(-time.Minute)
	writes := 0
	out := c.CheckWithProgress(ctx, []model.Proxy{p}, func([]model.Proxy) error { writes++; return nil })
	assert.Empty(t, out)
	assert.Zero(t, writes)
}

func TestProbeRejectsGatewayErrorsAndPortal(t *testing.T) {
	for _, code := range []int{http.StatusProxyAuthRequired, http.StatusBadGateway, http.StatusFound, http.StatusOK} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodConnect {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer conn.Close()
				_, _ = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
				_ = rw.Flush()
				req, err := http.ReadRequest(rw.Reader)
				if err != nil {
					return
				}
				defer req.Body.Close()
				resp := &http.Response{StatusCode: code, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, ContentLength: 0}
				_ = resp.Write(conn)
			}))
			defer srv.Close()
			host, port := hostPortOf(srv.URL)
			p := mkProxy(host, port, model.SchemeHTTP)
			_, err := (&realDoer{}).Probe(context.Background(), p, "http://target.invalid/generate_204", time.Second)
			require.Error(t, err)
			assert.False(t, errors.Is(err, context.DeadlineExceeded))
		})
	}
}

func TestConcurrentRunsShareWorkerLimit(t *testing.T) {
	var active, peak atomic.Int32
	probe := probeFunc(func(context.Context, model.Proxy, string, time.Duration) (Result, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		return Result{StatusCode: http.StatusNoContent}, nil
	})
	c := New(2, 1, "http://target", 1024, WithDialer(&stubDialer{}), WithProber(probe))
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out := c.Check(context.Background(), []model.Proxy{mkProxy("a", 80, model.SchemeHTTP), mkProxy("b", 80, model.SchemeHTTP)})
			assert.Len(t, out, 2)
		}()
	}
	wg.Wait()
	assert.Equal(t, int32(2), peak.Load())
}
