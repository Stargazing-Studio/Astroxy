package model

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestStabilityWindowOrderingAndSnapshotIsolation(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	p := Proxy{}
	for i := range 40 {
		p.RecordStability(start.Add(time.Duration(i)*time.Minute), i%2 == 0)
	}
	before := p
	s := p.Stability.Summary(time.Now())
	require.Equal(t, 32, s.Samples)
	require.Equal(t, 16, s.Successes)
	require.Equal(t, 31, s.Transitions)
	require.Equal(t, start.Add(8*time.Minute).UnixNano(), s.Since.UnixNano())
	p.RecordStability(start.Add(39*time.Minute), false)
	require.Equal(t, before.Stability.Summary(time.Now()), p.Stability.Summary(time.Now()))
	p.RecordStability(time.Now().Add(-time.Second), true)
	require.Equal(t, 16, before.Stability.Summary(time.Now()).Successes)
	require.NotSame(t, before.Stability, p.Stability)
	require.Less(t, p.Stability.Reliability(time.Now()), 1.0)
	require.Equal(t, 1.0, p.Stability.Reliability(time.Now().Add(25*time.Hour)))
	require.Zero(t, p.Stability.Summary(time.Now().Add(25*time.Hour)).Samples)
	data, err := json.Marshal(p)
	require.NoError(t, err)
	var loaded Proxy
	require.NoError(t, json.Unmarshal(data, &loaded))
	require.Equal(t, p.Stability, loaded.Stability)
	var absent *ProbeStability
	require.Equal(t, 1.0, absent.Reliability(time.Now()))
	require.Zero(t, absent.Summary(time.Now()).Samples)
}
