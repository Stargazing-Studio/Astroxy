package scheduler

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestEngineSkippedCheckPreservesStoredHealth(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	p := model.Proxy{ID: "node", Alive: true, FailureCount: 2, ProbeFailureStreak: 2}
	require.NoError(t, st.Save(ctx, p))
	s := New(nil, &fakeChecker{}, st, Config{})
	checked := p
	checked.CheckSkipped = "engine_unavailable"
	s.finishCheck(&checked)
	out, err := s.persistCheckOutcomes(ctx, []model.Proxy{checked})
	require.NoError(t, err)
	require.Equal(t, 1, out.skipped)
	stored, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, p, stored)
}
