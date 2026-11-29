package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestDistinctExitsAfterFormatFilterBeforeLimit(t *testing.T) {
	s, st, _, _ := newServer(t)
	now := time.Now()
	ps := []model.Proxy{}
	for i, item := range []struct {
		id, scheme, exit string
		latency          int
	}{
		{"unsupported", "socks4", "203.0.113.1", 1},
		{"slow", "http", "203.0.113.1", 100},
		{"fast", "http", "::ffff:203.0.113.1", 10},
		{"second", "http", "2001:db8::1", 20},
		{"unknown", "http", "", 2},
		{"bad-exit", "http", "invalid", 3},
	} {
		ps = append(ps, model.Proxy{ID: item.id, Host: item.id + ".example", Port: 8000 + i, Scheme: item.scheme, EgressIP: item.exit, LatencyMs: item.latency, Alive: true, Enabled: true, LastCheck: now})
	}
	require.NoError(t, st.BulkSave(context.Background(), ps))
	token := loginOK(t, s)
	w := do(s, "GET", "/api/distribute?unique_exit_ip=true&count=50", token)
	require.Equal(t, 200, w.Code, w.Body.String())
	var got distributeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, 2, got.Total)
	require.Equal(t, 2, got.Returned)
	require.Equal(t, 2, got.UniqueExitIPs)
	require.Equal(t, "fast", got.Nodes[0].ID)
	w = do(s, "GET", "/api/sub?token="+testSubToken+"&format=clash&unique_exit_ip=true&limit=1", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "fast.example")
	require.NotContains(t, w.Body.String(), "slow.example")
	require.Equal(t, "2", w.Header().Get("X-Astroxy-Candidate-Count"))
	require.Equal(t, "1", w.Header().Get("X-Astroxy-Node-Count"))
	w = do(s, "GET", "/api/distribute?unique_exit_ip=true&unknown_exit_ip=include&count=50", token)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, 4, got.Returned)
	require.Equal(t, 2, got.UniqueExitIPs)
	require.Equal(t, 2, got.UnknownExitIPs)
	remaining, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	require.Len(t, remaining, 6)
	for _, q := range []string{"unique_exit_ip=oops", "unknown_exit_ip=include", "unique_exit_ip=true&unknown_exit_ip=oops"} {
		require.Equal(t, 400, do(s, "GET", "/api/distribute?"+q, token).Code)
	}
}
