package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestExpiredHealthExcludedFromDistributionAndSubscription(t *testing.T) {
	s, st, _, a := newServer(t)
	p := model.Proxy{ID: "stale", Host: "192.0.2.1", Port: 8080, Scheme: model.SchemeHTTP, Enabled: true, Alive: true, LastCheck: time.Now().Add(-2 * model.HealthMaxAge)}
	require.NoError(t, st.Save(context.Background(), p))
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "GET", "/api/distribute", tok)
	require.Equal(t, 200, w.Code)
	var out distributeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Zero(t, out.Total)
	w = do(s, "GET", "/api/sub?format=plain&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Empty(t, nonEmptyLines(w.Body.String()))
	w = do(s, "GET", "/api/sub?format=plain&alive=false&token="+testSubToken, "")
	assert.Contains(t, w.Body.String(), "192.0.2.1")
}

func TestManualProbeClearsRetryBackoff(t *testing.T) {
	s, st, _, _ := newServer(t)
	s.cfg.Scheduler.CheckIntervalS = 300
	p := model.Proxy{ID: "node", Scheme: model.SchemeHTTP, Enabled: true, LastCheck: time.Now().Add(-time.Minute), NextCheckAt: time.Now().Add(time.Hour), ProbeFailureStreak: 10}
	require.NoError(t, st.Save(context.Background(), p))
	p.Alive, p.LastCheck = true, time.Now()
	got, err := s.persistProbe(context.Background(), p)
	require.NoError(t, err)
	assert.Zero(t, got.ProbeFailureStreak)
	assert.Equal(t, 5*time.Minute, got.NextCheckAt.Sub(got.LastCheck))
}
