package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestGetManyBackendsAndFallback(t *testing.T) {
	for _, backend := range []string{"mem", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store
			var err error
			switch backend {
			case "mem":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "batch.db"))
			case "sqlite":
				st, err = OpenSQLStore(driverSQLite, filepath.Join(t.TempDir(), "batch.db"))
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			nodes := make([]model.Proxy, 1203)
			ids := make([]string, 0, len(nodes)+3)
			for i := range nodes {
				nodes[i] = model.Proxy{ID: fmt.Sprintf("node-%04d", i), Host: "node.example", Port: i + 1, Enabled: true}
				ids = append(ids, nodes[i].ID)
			}
			nodes[0].ID = "node'); DROP TABLE proxies; --"
			ids[0] = nodes[0].ID
			ids = append(ids, "missing", ids[0], "")
			ctx := context.Background()
			require.NoError(t, st.BulkSave(ctx, nodes))
			for _, reader := range []Store{st, struct{ Store }{st}} {
				got, err := GetMany(ctx, reader, ids)
				require.NoError(t, err)
				require.Len(t, got, len(nodes))
				for _, p := range nodes {
					assert.Equal(t, p, got[p.ID])
				}
				empty, err := GetMany(ctx, reader, nil)
				require.NoError(t, err)
				assert.Empty(t, empty)
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				_, err = GetMany(canceled, reader, ids)
				assert.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}

type failingBatchFallback struct{ Store }

func (failingBatchFallback) Get(context.Context, string) (model.Proxy, error) {
	return model.Proxy{}, errors.New("read failed")
}

func TestGetManyPropagatesReadErrors(t *testing.T) {
	got, err := GetMany(context.Background(), failingBatchFallback{NewMemStore()}, []string{"node"})
	require.ErrorContains(t, err, "read failed")
	assert.Nil(t, got)
}
