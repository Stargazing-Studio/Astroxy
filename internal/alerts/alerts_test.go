package alerts

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestAlertDurationDedupRecoveryAndRetries(t *testing.T) {
	var requests []Event
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e Event
		json.NewDecoder(r.Body).Decode(&e)
		requests = append(requests, e)
		if len(requests) < 3 {
			w.WriteHeader(503)
		} else {
			w.WriteHeader(204)
		}
	}))
	defer receiver.Close()
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	m := New(policy)
	defer m.Client.CloseIdleConnections()
	cfg := Config{Enabled: true, URL: receiver.URL, Rules: []Rule{{Name: "pool", Kind: "pool_low", Threshold: 1, ForSeconds: 10}}}
	m.Configure(cfg)
	now := time.Now()
	m.Observe(Snapshot{}, now)
	m.Deliver(context.Background(), now)
	require.Empty(t, requests)
	m.Observe(Snapshot{}, now.Add(10*time.Second))
	m.Deliver(context.Background(), now.Add(10*time.Second))
	require.Len(t, requests, 1)
	m.Configure(cfg)
	m.Observe(Snapshot{}, now.Add(20*time.Second))
	m.Deliver(context.Background(), now.Add(20*time.Second))
	m.Deliver(context.Background(), now.Add(40*time.Second))
	require.Len(t, requests, 3)
	require.Equal(t, requests[0].ID, requests[2].ID)
	m.Observe(Snapshot{}, now.Add(45*time.Second))
	m.Deliver(context.Background(), now.Add(45*time.Second))
	require.Len(t, requests, 3)
	p := model.Proxy{Alive: true, Enabled: true, LastCheck: time.Now(), HealthExpiresAt: now.Add(time.Hour)}
	m.Observe(Snapshot{Nodes: []model.Proxy{p}}, now.Add(50*time.Second))
	m.Deliver(context.Background(), now.Add(50*time.Second))
	require.Len(t, requests, 4)
	require.Equal(t, "resolved", requests[3].State)
	items, err := m.Status()
	require.Empty(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "delivered", items[0].State)
}

func TestAlertPrivateRedirectAndCancellation(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	defer target.Close()
	m := New(nil)
	m.Configure(Config{Enabled: true, URL: target.URL, Rules: []Rule{{Name: "pool", Kind: "pool_low", Threshold: 1}}})
	now := time.Now()
	m.Observe(Snapshot{}, now)
	m.Deliver(context.Background(), now)
	require.Zero(t, hits.Load())
	items, _ := m.Status()
	require.Equal(t, "retrying", items[0].State)
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	m = New(policy)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer redirect.Close()
	m.Configure(Config{Enabled: true, URL: redirect.URL, Rules: []Rule{{Name: "pool", Kind: "pool_low", Threshold: 1}}})
	m.Observe(Snapshot{}, now)
	m.Deliver(context.Background(), now)
	require.Zero(t, hits.Load())
	started := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	}))
	defer slow.Close()
	m.Configure(Config{Enabled: true, URL: slow.URL, Rules: []Rule{{Name: "pool", Kind: "pool_low", Threshold: 1}}})
	m.Observe(Snapshot{}, now)
	done := make(chan struct{})
	go func() { m.Deliver(context.Background(), now); close(done) }()
	<-started
	m.Configure(Config{})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("configuration did not cancel delivery")
	}
	items, _ = m.Status()
	for _, d := range items {
		require.NotEqual(t, "pending", d.State)
	}
}

func TestAlertSourceAndProbeConditions(t *testing.T) {
	now := time.Now()
	s := Snapshot{Sources: []Source{{ID: "source", Enabled: true, Failures: 3}}, Probes: []Probe{{ID: "probe", Enabled: true, LastSeen: now.Add(-time.Hour), EnabledSince: now.Add(-time.Minute)}}}
	bad, value, ok := condition(Rule{Kind: "source_failures", ObjectID: "source", Threshold: 3}, s, now)
	require.True(t, bad && ok)
	require.Equal(t, 3, value)
	bad, _, ok = condition(Rule{Kind: "probe_offline", ObjectID: "probe", Threshold: 120}, s, now)
	require.False(t, bad)
	require.True(t, ok)
	bad, _, _ = condition(Rule{Kind: "probe_offline", ObjectID: "probe", Threshold: 120}, s, now.Add(time.Minute))
	require.True(t, bad)
}
