package selection

import (
	"bytes"
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
	"time"
)

func TestSelectionsOwnershipVersionsAndBackup(t *testing.T) {
	for _, backend := range []string{"memory", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st store.Store
			var err error
			switch backend {
			case "memory":
				st = store.NewMemStore()
			case "bbolt":
				st, err = store.OpenBoltStore(filepath.Join(t.TempDir(), "pool.db"))
			case "sqlite":
				st, err = store.OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "pool.db"))
			}
			require.NoError(t, err)
			defer st.Close()
			r := Repository{Store: st}
			ctx := context.Background()
			rec := Record{Name: "JP", Kind: "view", Spec: model.SelectionSpec{Version: 1, Countries: []string{"JP"}}}
			rec, err = r.Save(ctx, rec, "alice", false)
			require.NoError(t, err)
			require.Equal(t, uint64(1), rec.Version)
			_, err = r.Save(ctx, rec, "bob", true)
			require.ErrorIs(t, err, ErrForbidden)
			updated, err := r.Save(ctx, rec, "alice", false)
			require.NoError(t, err)
			_, err = r.Save(ctx, rec, "alice", false)
			require.ErrorIs(t, err, ErrConflict)
			items, err := r.List(ctx, "bob")
			require.NoError(t, err)
			require.Empty(t, items)
			var buf bytes.Buffer
			require.NoError(t, st.Backup(ctx, &buf))
			require.NoError(t, st.Restore(ctx, bytes.NewReader(buf.Bytes())))
			got, err := r.Get(ctx, rec.ID)
			require.NoError(t, err)
			require.Equal(t, updated, got)
			err = r.Delete(ctx, rec.ID, "bob", true, updated.Version)
			require.ErrorIs(t, err, ErrForbidden)
			require.NoError(t, r.Delete(ctx, rec.ID, "alice", false, updated.Version))
		})
	}
}

type viewFixture struct {
	calls int
	nodes []model.Proxy
}

func (v *viewFixture) HealthyView(context.Context, []model.Proxy, string) ([]model.Proxy, error) {
	v.calls++
	return v.nodes, nil
}

func TestGroupRuntimeUsesRemoteEvidenceAndLocalHealth(t *testing.T) {
	st := store.NewMemStore()
	ctx := context.Background()
	repo := Repository{Store: st}
	rec, err := repo.Save(ctx, Record{Name: "Tokyo", Kind: "group", Spec: model.SelectionSpec{Version: 1, ProbeView: "remote", MaxLatency: 100}}, "admin", true)
	require.NoError(t, err)
	now := time.Now()
	local := model.Proxy{ID: "n", Host: "proxy.example", Port: 80, Scheme: "http", Enabled: true, Alive: true, LastCheck: now, LatencyMs: 500}
	remote := local
	remote.LatencyMs = 50
	remote.HealthExpiresAt = now.Add(time.Minute)
	view := &viewFixture{nodes: []model.Proxy{remote}}
	runtime := Runtime{Store: st, View: func() ViewProjector { return view }}
	for range 2 {
		out, err := runtime.Filter(ctx, []model.Proxy{local}, rec.ID)
		require.NoError(t, err)
		require.Len(t, out, 1)
		require.Equal(t, 500, out[0].LatencyMs)
	}
	require.Equal(t, 1, view.calls)
	local.Alive = false
	out, err := runtime.Filter(ctx, []model.Proxy{local}, rec.ID)
	require.NoError(t, err)
	require.Empty(t, out)
	local.Alive = true
	rec.Spec.MaxLatency = 10
	_, err = repo.Save(ctx, rec, "admin", true)
	require.NoError(t, err)
	out, err = runtime.Filter(ctx, []model.Proxy{local}, rec.ID)
	require.NoError(t, err)
	require.Empty(t, out)
	require.Equal(t, 2, view.calls)
}
