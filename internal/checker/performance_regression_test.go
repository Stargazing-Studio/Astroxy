package checker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestBoundedCheckQueuePreservesAllResultsAfterPanic(t *testing.T) {
	nodes := make([]model.Proxy, 300)
	for i := range nodes {
		nodes[i] = mkProxy(fmt.Sprintf("node-%d", i), 80, model.SchemeHTTP)
	}
	c := New(3, 1, "http://target", 1024, WithDialer(&stubDialer{}), WithProber(probeFunc(func(_ context.Context, p model.Proxy, _ string, _ time.Duration) (Result, error) {
		if p.ID == nodes[0].ID {
			panic("bad probe")
		}
		return Result{StatusCode: http.StatusNoContent}, nil
	})))
	out := c.Check(context.Background(), nodes)
	require.Len(t, out, len(nodes))
	seen := map[string]bool{}
	for _, p := range out {
		assert.False(t, seen[p.ID])
		seen[p.ID] = true
		if p.ID == nodes[0].ID {
			assert.False(t, p.Alive)
			assert.Contains(t, p.LatestError, "bad probe")
		} else {
			assert.True(t, p.Alive)
		}
	}
	assert.Empty(t, c.slots)
}

func TestProgressAbortCancelsAndJoinsWorkers(t *testing.T) {
	var active atomic.Int64
	started := make(chan struct{})
	c := New(2, 10, "http://target", 1024, WithDialer(&stubDialer{}), WithProber(probeFunc(func(ctx context.Context, p model.Proxy, _ string, _ time.Duration) (Result, error) {
		active.Add(1)
		defer active.Add(-1)
		if p.Host == "slow" {
			close(started)
			<-ctx.Done()
			return Result{}, ctx.Err()
		}
		<-started
		return Result{StatusCode: http.StatusNoContent}, nil
	})))
	nodes := []model.Proxy{mkProxy("slow", 80, model.SchemeHTTP), mkProxy("fast", 80, model.SchemeHTTP)}
	done := make(chan []model.Proxy, 1)
	go func() {
		done <- c.CheckWithProgress(context.Background(), nodes, func([]model.Proxy) error {
			return errors.New("storage unavailable")
		}, 1)
	}()
	select {
	case out := <-done:
		require.Len(t, out, 1)
		assert.Zero(t, active.Load())
		assert.Empty(t, c.slots)
	case <-time.After(2 * time.Second):
		t.Fatal("aborted check left workers blocked")
	}
}

type slowCountryResolver struct{}

func (slowCountryResolver) Country(ctx context.Context, _ string) (string, string, error) {
	<-ctx.Done()
	return "", "", ctx.Err()
}

func TestCountryMetadataHasItsOwnDeadline(t *testing.T) {
	for _, mode := range []string{"dns", "geo"} {
		t.Run(mode, func(t *testing.T) {
			egress := "203.0.113.1"
			if mode == "dns" {
				egress = ""
			}
			c := New(1, 1, "http://target", 1024, WithDialer(&stubDialer{}),
				WithProber(probeFunc(func(context.Context, model.Proxy, string, time.Duration) (Result, error) {
					return Result{StatusCode: http.StatusNoContent, EgressIP: egress}, nil
				})), WithGeoResolver(slowCountryResolver{}),
				WithHostResolver(hostResolverFunc(func(ctx context.Context, _ string) (string, error) {
					<-ctx.Done()
					return "", ctx.Err()
				})))
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			ts := c.timeoutSnapshot()
			ts.echo = 25 * time.Millisecond
			start := time.Now()
			got := c.checkOne(ctx, mkProxy("node.example", 80, model.SchemeHTTP), ts)
			assert.True(t, got.Alive)
			assert.Empty(t, got.LatestError)
			assert.Less(t, time.Since(start), 500*time.Millisecond)
			assert.NoError(t, ctx.Err())
		})
	}
}
