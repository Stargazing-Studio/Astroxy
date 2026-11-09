package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestHealthExpiresIndependentlyOfSourceRefresh(t *testing.T) {
	now := time.Now()
	p := Proxy{Enabled: true, Alive: true, LastCheck: now.Add(-HealthMaxAge - time.Second), ExpiresAt: now.Add(24 * time.Hour)}
	assert.False(t, p.HealthFresh(now))
	assert.Equal(t, StatusUnavailable, p.CurrentStatus())
	p.HealthExpiresAt = now.Add(time.Minute)
	assert.True(t, p.HealthFresh(now))
	p.ExpiresAt = now.Add(-time.Second)
	assert.False(t, p.HealthFresh(now))
}

func TestProbeBackoffAndRecovery(t *testing.T) {
	p := Proxy{LastCheck: time.Now(), ProbeFailureStreak: 1}
	p.ScheduleNextCheck(5 * time.Minute)
	assert.Equal(t, 10*time.Minute, p.NextCheckAt.Sub(p.LastCheck))
	p.ProbeFailureStreak = 20
	p.ScheduleNextCheck(5 * time.Minute)
	assert.Equal(t, time.Hour, p.NextCheckAt.Sub(p.LastCheck))
	p.Alive = true
	p.ScheduleNextCheck(5 * time.Minute)
	assert.Equal(t, 5*time.Minute, p.NextCheckAt.Sub(p.LastCheck))
	assert.Equal(t, HealthMaxAge, p.HealthExpiresAt.Sub(p.LastCheck))
}
