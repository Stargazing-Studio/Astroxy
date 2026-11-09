package main

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type countedVersionStore struct {
	store.Store
	lists atomic.Int64
}

func (s *countedVersionStore) ProxyVersion(ctx context.Context) (uint64, error) {
	return s.Store.(interface {
		ProxyVersion(context.Context) (uint64, error)
	}).ProxyVersion(ctx)
}

func (s *countedVersionStore) List(ctx context.Context, f store.Filter) ([]model.Proxy, error) {
	s.lists.Add(1)
	return s.Store.List(ctx, f)
}

func TestEntryCandidatesFollowWritesDeletesReaperAndRestore(t *testing.T) {
	for _, backend := range []string{"bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st store.Store
			var err error
			path := filepath.Join(t.TempDir(), "nodes.db")
			if backend == "bbolt" {
				st, err = store.OpenBoltStore(path)
			} else {
				st, err = store.OpenSQLStore(backend, path)
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			ctx := context.Background()
			source := &storeNodeSource{st: st}
			p := model.Proxy{ID: "node", Scheme: model.SchemeHTTP, Alive: true, Enabled: true, LastCheck: time.Now()}
			assertCount := func(want int) {
				t.Helper()
				got, err := source.HealthyNodes(ctx)
				require.NoError(t, err)
				require.Len(t, got, want)
			}
			assertCount(0)
			require.NoError(t, st.Save(ctx, p))
			assertCount(1)
			var backup bytes.Buffer
			require.NoError(t, st.Backup(ctx, &backup))
			p.Enabled = false
			require.NoError(t, st.Save(ctx, p))
			assertCount(0)
			p.Enabled, p.Status = true, model.StatusBlacklisted
			require.NoError(t, st.Save(ctx, p))
			assertCount(0)
			p.Status = model.StatusHealthy
			require.NoError(t, st.BulkSave(ctx, []model.Proxy{p}))
			assertCount(1)
			require.NoError(t, st.Delete(ctx, p.ID))
			assertCount(0)
			p.ExpiresAt = time.Now().Add(time.Minute)
			require.NoError(t, st.Save(ctx, p))
			assertCount(1)
			removed, err := st.DeleteStale(ctx, time.Now().Add(time.Hour))
			require.NoError(t, err)
			require.Equal(t, 1, removed)
			assertCount(0)
			require.NoError(t, st.Restore(ctx, &backup))
			assertCount(1)
			got, err := source.NodeByID(ctx, p.ID)
			require.NoError(t, err)
			assert.True(t, got.Enabled)
		})
	}
}

func TestVersionedCandidatesExpireWithoutWritesAndOwnNestedData(t *testing.T) {
	st, err := store.OpenBoltStore(filepath.Join(t.TempDir(), "nodes.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	deadline := time.Now().Add(150 * time.Millisecond)
	p := model.Proxy{ID: "health", Scheme: model.SchemeHTTP, Alive: true, Enabled: true, LastCheck: time.Now(), HealthExpiresAt: deadline, Tags: []string{"keep"}, Transport: &model.Transport{
		WSHeaders: map[string]string{"Host": "keep"}, ALPN: []string{"h2"},
		PluginOpts: map[string]any{"nested": []any{map[string]any{"value": "keep"}}},
		HTTPOpts:   map[string]any{"path": []any{"/keep"}}, H2Opts: map[string]any{"host": "keep"},
	}}
	q := p
	q.ID, q.HealthExpiresAt, q.ExpiresAt = "ttl", time.Now().Add(time.Hour), deadline
	require.NoError(t, st.BulkSave(ctx, []model.Proxy{p, q}))
	counted := &countedVersionStore{Store: st}
	source := &storeNodeSource{st: counted}
	got, err := source.HealthyNodes(ctx)
	require.NoError(t, err)
	require.Len(t, got, 2)
	got[0].Tags[0] = "changed"
	got[0].Transport.SNI = "changed"
	got[0].Transport.WSHeaders["Host"] = "changed"
	got[0].Transport.ALPN[0] = "changed"
	got[0].Transport.PluginOpts["nested"].([]any)[0].(map[string]any)["value"] = "changed"
	got[0].Transport.HTTPOpts["path"].([]any)[0] = "/changed"
	got[0].Transport.H2Opts["host"] = "changed"
	again, err := source.HealthyNodes(ctx)
	require.NoError(t, err)
	require.Len(t, again, 2)
	assert.Equal(t, []string{"keep"}, again[0].Tags)
	assert.Empty(t, again[0].Transport.SNI)
	assert.Equal(t, "keep", again[0].Transport.WSHeaders["Host"])
	assert.Equal(t, []string{"h2"}, again[0].Transport.ALPN)
	assert.Equal(t, "keep", again[0].Transport.PluginOpts["nested"].([]any)[0].(map[string]any)["value"])
	assert.Equal(t, "/keep", again[0].Transport.HTTPOpts["path"].([]any)[0])
	assert.Equal(t, "keep", again[0].Transport.H2Opts["host"])
	require.Eventually(t, func() bool {
		nodes, err := source.HealthyNodes(ctx)
		return err == nil && len(nodes) == 0
	}, time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(1), counted.lists.Load())
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = source.HealthyNodes(canceled)
	assert.ErrorIs(t, err, context.Canceled)
	require.NoError(t, st.Close())
	_, err = source.HealthyNodes(ctx)
	assert.Error(t, err)
}

func TestConcurrentCandidatesShareOneSnapshot(t *testing.T) {
	st, err := store.OpenBoltStore(filepath.Join(t.TempDir(), "nodes.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	require.NoError(t, st.Save(ctx, model.Proxy{ID: "node", Scheme: model.SchemeHTTP, Alive: true, Enabled: true, LastCheck: time.Now()}))
	counted := &countedVersionStore{Store: st}
	source := &storeNodeSource{st: counted}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			nodes, err := source.HealthyNodes(ctx)
			if err != nil || len(nodes) != 1 {
				t.Errorf("candidates=%d, err=%v", len(nodes), err)
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int64(1), counted.lists.Load())
}
