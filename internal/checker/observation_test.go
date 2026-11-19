package checker

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

type targetObservationProber struct{ calls []string }

func (p *targetObservationProber) Probe(_ context.Context, _ model.Proxy, target string, _ time.Duration) (Result, error) {
	p.calls = append(p.calls, target)
	if target == "https://one.example/204" {
		return Result{}, errors.New("target timeout")
	}
	return Result{StatusCode: http.StatusNoContent, LatencyMs: 12}, nil
}

func TestObservationKeepsFailedTargetsAndDoesNotInventUntestedResults(t *testing.T) {
	prober := &targetObservationProber{}
	c := New(1, 5, "https://one.example/204", 0, WithDialer(&stubDialer{}), WithProber(prober), WithSpeedtestFallbacks([]string{"https://two.example/204", "https://three.example/204"}), WithEchoURLs([]string{}))
	p := c.Check(context.Background(), []model.Proxy{{ID: "node", Host: "proxy.example", Port: 8080, Scheme: "http"}})[0]
	require.True(t, p.Alive)
	require.Empty(t, p.LatestError)
	require.Equal(t, []string{"https://one.example/204", "https://two.example/204"}, prober.calls)
	require.NotNil(t, p.Observation)
	require.Equal(t, "success", p.Observation.Steps[0].State)
	require.Equal(t, "failed", p.Observation.Steps[1].State)
	require.Equal(t, "target timeout", p.Observation.Steps[1].Error)
	require.Equal(t, "success", p.Observation.Steps[2].State)
	require.Equal(t, "not_tested", p.Observation.Steps[3].State)
	require.EqualValues(t, 3000, p.Observation.Steps[1].TimeoutMS)
}
