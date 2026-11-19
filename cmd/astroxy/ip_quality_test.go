package main

import (
	"context"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/nodelock"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

type testQuality struct{}

func (testQuality) Evaluate(context.Context, string) checker.QualityResult {
	return checker.QualityResult{Type: "vpn", Score: 30, ASN: 42, Org: "test"}
}

type qualityChangingStore struct{ store.Store }

func (s qualityChangingStore) List(ctx context.Context, f store.Filter) ([]model.Proxy, error) {
	nodes, err := s.Store.List(ctx, f)
	p, err := s.Store.Get(ctx, "0")
	if err != nil {
		return nil, err
	}
	p.Name = "edited"
	p.EgressIP = "198.51.100.1"
	if err = s.Store.Save(ctx, p); err != nil {
		return nil, err
	}
	if err = s.Store.Delete(ctx, "1"); err != nil {
		return nil, err
	}
	return nodes, err
}

func TestQualityDatabaseRefreshRescoresAllAliveNodesWithoutChangingHealth(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	stamp := time.Now().Add(-time.Minute)
	for i := 0; i < 300; i++ {
		require.NoError(t, st.Save(ctx, model.Proxy{ID: fmt.Sprint(i), Host: "node", Port: 80, Scheme: "http", Name: "original", Alive: true, Enabled: true, EgressIP: "203.0.113.42", LastCheck: stamp, SuccessCount: 7}))
	}
	chk := checker.New(1, 1, "", 0, checker.WithQualityEvaluator(testQuality{}))
	require.NoError(t, rescoreIPQuality(ctx, qualityChangingStore{st}, nodelock.New(), chk))
	nodes, err := st.List(ctx, store.Filter{})
	require.NoError(t, err)
	require.Len(t, nodes, 299)
	for _, p := range nodes {
		require.Equal(t, 30, p.IPQualityScore)
		require.Equal(t, "evaluated", p.IPQualityStatus)
		require.Equal(t, stamp, p.LastCheck)
		require.Equal(t, 7, p.SuccessCount)
		if p.ID == "0" {
			require.Equal(t, "edited", p.Name)
			require.Equal(t, "198.51.100.1", p.EgressIP)
		}
	}
}
