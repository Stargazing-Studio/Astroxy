package entry

import (
	"context"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/stretchr/testify/require"
	"math/rand"
	"testing"
	"time"
)

func TestWeightedSelectionUsesReliabilityWithoutExcludingNodes(t *testing.T) {
	selector := &weightedSelector{rng: rand.New(rand.NewSource(1))}
	nodes := []model.Proxy{{ID: "stable", LatencyMs: 100, SelectionReliability: 1}, {ID: "flapping", LatencyMs: 100, SelectionReliability: 0.1}}
	counts := map[string]int{}
	for range 10000 {
		p, ok := selector.Select(nodes)
		require.True(t, ok)
		counts[p.ID]++
	}
	require.Greater(t, counts["stable"], 8500)
	require.Greater(t, counts["flapping"], 500)
}

func TestTargetRejectionAndCancellationDoNotQuarantine(t *testing.T) {
	recorder := metrics.New(0)
	blacklist := &stubBlacklister{}
	svc := New(Config{UnhealthyThreshold: 1, AutoBlacklist: true}, &stubSource{}, WithRecorder(recorder), WithBlacklister(blacklist))
	for _, err := range []error{context.Canceled, proxydial.ErrEngineUnavailable, &proxydial.TargetRejection{Protocol: "http", Code: 403}, &proxydial.TargetRejection{Protocol: "socks5", Code: 4}} {
		svc.recordNodeFailure(model.Proxy{ID: "a"}, err)
	}
	require.Zero(t, recorder.Snapshot("a").FailureCount)
	svc.recordNodeFailure(model.Proxy{ID: "a"}, errors.New("proxy handshake corrupt"))
	require.EqualValues(t, 1, recorder.Snapshot("a").FailureCount)
}

func TestPassiveReliabilityDecaysAndRecovers(t *testing.T) {
	now := time.Now()
	m := metrics.New(0).WithClock(func() time.Time { return now })
	for range 3 {
		m.RecordFailure("a")
	}
	require.Equal(t, 1.0, m.ForwardReliability("a"))
	m.RecordFailure("a")
	require.InDelta(t, 0.1, m.ForwardReliability("a"), 0.001)
	for range 10 {
		m.RecordSuccess("a")
	}
	require.Greater(t, m.ForwardReliability("a"), 0.85)
	now = now.Add(16 * time.Minute)
	require.Equal(t, 1.0, m.ForwardReliability("a"))
}
