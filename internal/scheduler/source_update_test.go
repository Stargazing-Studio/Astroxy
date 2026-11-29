package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type sourceFetchFunc func(context.Context, string) ([]model.RawProxy, error)

func (f sourceFetchFunc) FetchSource(ctx context.Context, id string) ([]model.RawProxy, error) {
	return f(ctx, id)
}

func TestSourceRefreshPreservesConcurrentDisableAndDelete(t *testing.T) {
	for _, action := range []string{"disable", "delete"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			st := store.NewMemStore()
			src := store.Source{ID: "origin", Name: "source", Enabled: true, RefreshInterval: "1h"}
			require.NoError(t, st.SaveSource(ctx, src))
			fetcher := sourceFetchFunc(func(context.Context, string) ([]model.RawProxy, error) {
				if action == "delete" {
					require.NoError(t, st.DeleteSource(ctx, src.ID))
				} else {
					require.NoError(t, st.UpdateSource(ctx, src.ID, func(s *store.Source) error {
						s.Enabled, s.RefreshInterval = false, "24h"
						return nil
					}))
				}
				return []model.RawProxy{{Host: "192.0.2.1", Port: 8080, Scheme: model.SchemeHTTP}}, nil
			})
			s := New(nil, nil, st, Config{}, WithSourceStore(st), WithSourceManager(fetcher))
			_, err := s.RefreshSource(ctx, src.ID)
			if action == "delete" {
				require.ErrorIs(t, err, store.ErrSourceNotFound)
				_, err = st.GetSource(ctx, src.ID)
				require.ErrorIs(t, err, store.ErrSourceNotFound)
			} else {
				require.NoError(t, err)
				got, err := st.GetSource(ctx, src.ID)
				require.NoError(t, err)
				assert.False(t, got.Enabled)
				assert.Equal(t, "24h", got.RefreshInterval)
				assert.Equal(t, 24*time.Hour, got.NextRefresh.Sub(got.LastRefresh))
			}
			nodes, err := st.List(ctx, store.Filter{})
			require.NoError(t, err)
			assert.Empty(t, nodes)
		})
	}
}

func TestSourceQualityUsesIdentityForDuplicateNames(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	for _, id := range []string{"one", "two"} {
		require.NoError(t, st.SaveSource(ctx, store.Source{ID: id, Name: "same", Enabled: true}))
	}
	require.NoError(t, st.BulkSave(ctx, []model.Proxy{
		{ID: "a", Scheme: "http", Source: "same", SourceID: "one", LastCheck: time.Now(), Enabled: true, Alive: true},
		{ID: "b", Scheme: "http", Source: "same", SourceID: "two", LastCheck: time.Now(), Enabled: true, Alive: false},
		{ID: "legacy", Scheme: "http", Source: "same", LastCheck: time.Now(), Alive: true},
	}))
	s := New(nil, nil, st, Config{}, WithSourceStore(st))
	s.updateSourceQuality(ctx)
	first, err := st.GetSource(ctx, "one")
	require.NoError(t, err)
	assert.Equal(t, 1, first.HealthyCount)
	assert.Equal(t, 1, first.CheckedCount)
	second, err := st.GetSource(ctx, "two")
	require.NoError(t, err)
	assert.Zero(t, second.HealthyCount)
	assert.Equal(t, 1, second.CheckedCount)
}
