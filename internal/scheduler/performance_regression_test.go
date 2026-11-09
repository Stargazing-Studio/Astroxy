package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type batchAccessStore struct {
	store.Store
	sourceReads map[string]int
	writes      int
}

func (s *batchAccessStore) GetSource(ctx context.Context, id string) (store.Source, error) {
	s.sourceReads[id]++
	return s.Store.GetSource(ctx, id)
}

func (s *batchAccessStore) List(context.Context, store.Filter) ([]model.Proxy, error) {
	return nil, errors.New("unexpected full-pool scan")
}

func (s *batchAccessStore) BulkSave(ctx context.Context, ps []model.Proxy) error {
	s.writes++
	return s.Store.BulkSave(ctx, ps)
}

func TestFetchedBatchReadsEachSourceOnceAndPreservesLegacyState(t *testing.T) {
	ctx := context.Background()
	st := &batchAccessStore{Store: store.NewMemStore(), sourceReads: map[string]int{}}
	require.NoError(t, st.SaveSource(ctx, store.Source{ID: "enabled", Name: "renamed", Enabled: true}))
	require.NoError(t, st.SaveSource(ctx, store.Source{ID: "disabled"}))
	old := model.Proxy{Host: "legacy.example", Port: 8080, Scheme: model.SchemeHTTP, Username: "user", Password: "secret", SourceID: "enabled", Name: "operator name", Tags: []string{"keep"}, LastCheck: time.Now(), Alive: true, Enabled: false}
	old.ID = model.LegacyProxyID(old)
	require.NoError(t, st.Save(ctx, old))
	fresh := make([]model.Proxy, 0, 301)
	for _, sourceID := range []string{"enabled", "disabled", "deleted"} {
		for port := 1; port <= 100; port++ {
			p := model.Proxy{Host: "node.example", Port: port, Scheme: model.SchemeHTTP, SourceID: sourceID, Enabled: true}
			p.ID = model.ProxyIdentity(p)
			fresh = append(fresh, p)
		}
	}
	legacy := old
	legacy.ID, legacy.Enabled, legacy.Name, legacy.Alive, legacy.LastCheck, legacy.Tags = model.ProxyIdentity(old), true, "fetched name", false, time.Time{}, nil
	fresh = append(fresh, legacy)
	s := New(nil, nil, st, Config{}, WithSourceStore(st))
	require.NoError(t, s.saveFetched(ctx, fresh))
	assert.Equal(t, map[string]int{"enabled": 1, "disabled": 1, "deleted": 1}, st.sourceReads)
	got, err := st.Get(ctx, legacy.ID)
	require.NoError(t, err)
	assert.Equal(t, old.Name, got.Name)
	assert.Equal(t, old.Tags, got.Tags)
	assert.Equal(t, old.LastCheck, got.LastCheck)
	assert.True(t, got.Alive)
	assert.False(t, got.Enabled)
	assert.Equal(t, "renamed", got.Source)
	_, err = st.Get(ctx, old.ID)
	assert.ErrorIs(t, err, store.ErrNotFound)
	all, err := st.Store.List(ctx, store.Filter{})
	require.NoError(t, err)
	assert.Len(t, all, 101)
}

func TestDisabledFetchedBatchDoesNotTouchNodeStore(t *testing.T) {
	ctx := context.Background()
	st := &batchAccessStore{Store: store.NewMemStore(), sourceReads: map[string]int{}}
	s := New(nil, nil, st, Config{}, WithSourceStore(st))
	require.NoError(t, s.saveFetched(ctx, []model.Proxy{{ID: "node", SourceID: "deleted"}}))
	assert.Zero(t, st.writes)
}
