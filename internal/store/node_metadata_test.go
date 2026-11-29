package store

import (
	"bytes"
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
	"time"
)

func TestRetainedNodesAndPinnedPagesAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store
			var err error
			switch backend {
			case "memory":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "nodes.db"))
			case "sqlite":
				st, err = OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "nodes.db"))
			}
			require.NoError(t, err)
			defer st.Close()
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Second)
			a := model.Proxy{ID: "a", Host: "a.example", Port: 80, Scheme: "http", UserManaged: true, ExpiresAt: now.Add(-time.Hour)}
			b := a
			b.ID = "b"
			b.Pinned = true
			b.Retained = true
			b.ExpiresAt = now.Add(-time.Hour)
			b.Asset = model.AssetMetadata{Vendor: "Keep", Currency: "CNY", CostMinor: 100}
			require.NoError(t, st.BulkSave(ctx, []model.Proxy{a, b}))
			page, err := QueryNodes(ctx, st, NodeQuery{PinnedFirst: true, Limit: 1})
			require.NoError(t, err)
			require.Equal(t, "b", page.Items[0].ID)
			require.Equal(t, 2, page.Total)
			_, err = st.DeleteStale(ctx, now)
			require.NoError(t, err)
			_, err = st.Get(ctx, "b")
			require.NoError(t, err)
			_, err = st.Get(ctx, "a")
			require.NoError(t, err, "manual takeover survives TTL")
			stale := b
			stale.Retained = false
			removed, err := st.RetireNodes(ctx, []model.Proxy{stale}, now.Add(time.Hour), now)
			require.NoError(t, err)
			require.Empty(t, removed)
			var backup bytes.Buffer
			require.NoError(t, st.Backup(ctx, &backup))
			require.NoError(t, st.Restore(ctx, bytes.NewReader(backup.Bytes())))
			stored, err := st.Get(ctx, "b")
			require.NoError(t, err)
			require.Equal(t, b, stored)
		})
	}
}
