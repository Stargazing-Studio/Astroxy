package checker

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestEngineCapacityDoesNotChangeHealth(t *testing.T) {
	now := time.Now().Add(-time.Minute)
	p := model.Proxy{ID: "a", Host: "proxy.example", Port: 80, Scheme: "http", Alive: true, LastCheck: now, HealthExpiresAt: now.Add(time.Hour)}
	c := New(1, 1, "https://target.example", 1024, WithDialer(&stubDialer{}), WithDoer(&stubDoer{errs: map[string]error{p.Host: proxydial.ErrEngineUnavailable}}))
	result := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, result, 1)
	require.Equal(t, "engine_unavailable", result[0].CheckSkipped)
	require.True(t, result[0].Alive)
	require.Equal(t, now, result[0].LastCheck)
}
