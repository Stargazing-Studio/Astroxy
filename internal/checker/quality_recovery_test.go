package checker

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
	"time"
)

type fallbackEcho struct{ calls int }

func (*fallbackEcho) Probe(context.Context, model.Proxy, string, time.Duration) (Result, error) {
	return Result{StatusCode: http.StatusNoContent}, nil
}
func (e *fallbackEcho) Egress(ctx context.Context, _ model.Proxy, url string, _ time.Duration) (string, error) {
	e.calls++
	if url == "slow" {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return "203.0.113.42", ctx.Err()
}
func TestExitFallbackGetsIndependentTimeout(t *testing.T) {
	prober := &fallbackEcho{}
	c := New(1, 1, "http://target/generate_204", 1024, WithDialer(&stubDialer{}), WithProber(prober), WithEchoURLs([]string{"slow", "fast"}))
	ts := c.timeoutSnapshot()
	ts.echo = 10 * time.Millisecond
	got := c.checkOne(context.Background(), mkProxy("node", 80, "http"), ts)
	require.True(t, got.Alive)
	require.Equal(t, "203.0.113.42", got.EgressIP)
	require.Equal(t, 2, prober.calls)
	require.Equal(t, "database_unavailable", got.IPQualityStatus)
}
