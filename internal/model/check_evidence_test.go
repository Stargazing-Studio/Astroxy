package model

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestRecoverCheckErrorOnlyFromMatchingFailedObservation(t *testing.T) {
	now := time.Now()
	p := Proxy{Enabled: true, LastCheck: now, Observation: &ProbeObservation{CheckedAt: now, Steps: []ProbeStep{{Stage: "target", State: "failed", Error: "context deadline exceeded"}}}}
	require.Equal(t, "context deadline exceeded", p.LatestCheckError())
	p.Alive = true
	require.Empty(t, p.LatestCheckError())
	p.Alive = false
	p.Observation.CheckedAt = now.Add(-time.Minute)
	require.Empty(t, p.LatestCheckError())
	p.Observation.CheckedAt = now
	p.Observation.Steps = append(p.Observation.Steps, ProbeStep{Stage: "target", State: "success"}, ProbeStep{Stage: "exit_ip", State: "failed", Error: "optional echo failed"})
	require.Empty(t, p.LatestCheckError())
}

func TestBlockedCheckIsPendingWithoutChangingMeasuredHistory(t *testing.T) {
	now := time.Now()
	p := Proxy{Enabled: true, Alive: true, LastCheck: now.Add(-time.Minute), HealthExpiresAt: now.Add(time.Hour), SuccessCount: 5, FailureCount: 2}
	checked := p
	checked.CheckSkipped = "policy_blocked"
	checked.Observation = &ProbeObservation{CheckedAt: now}
	require.True(t, p.MergeSkippedCheck(checked))
	require.Equal(t, StatusPending, p.CurrentStatus())
	require.False(t, p.HealthFresh(now))
	require.Equal(t, 5, p.SuccessCount)
	require.Equal(t, 2, p.FailureCount)
	require.Equal(t, checked.LastCheck, p.LastCheck)
	older := checked
	older.Observation = &ProbeObservation{CheckedAt: now.Add(-time.Hour)}
	require.False(t, p.MergeSkippedCheck(older))
	p.Observation = &ProbeObservation{CheckedAt: now.Add(time.Minute)}
	p.LastCheck = p.Observation.CheckedAt
	require.Equal(t, StatusHealthy, p.CurrentStatus())
}

func TestLegacyPolicyFailureDoesNotBecomeUsableOrFailureVote(t *testing.T) {
	p := Proxy{Enabled: true, LastCheck: time.Now(), LatestError: "outbound address is not permitted: 198.18.0.8"}
	require.Equal(t, "policy_blocked", p.CheckBlockReason())
	require.Equal(t, StatusPending, p.CurrentStatus())
	require.False(t, p.HealthFresh(time.Now()))
}
