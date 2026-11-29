package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestUnknownAnonymityIncludesUnsetNodes(t *testing.T) {
	for _, backend := range []string{"mem", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store
			var err error
			switch backend {
			case "mem":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "nodes.db"))
			case "sqlite":
				st, err = OpenSQLStore(driverSQLite, filepath.Join(t.TempDir(), "nodes.db"))
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			ctx := context.Background()
			require.NoError(t, st.BulkSave(ctx, []model.Proxy{
				{ID: "unset"}, {ID: "unknown", Anonymity: "unknown"}, {ID: "old-label", Anonymity: "elite"},
				{ID: "elite", Anonymity: "elite", AnonymityEvidence: "request-echo"},
			}))
			ps, err := st.List(ctx, Filter{Anonymity: "unknown"})
			require.NoError(t, err)
			require.Len(t, ps, 3)
			for _, p := range ps {
				require.Equal(t, "unknown", p.AnonymityOrUnknown())
			}
			ps, err = st.List(ctx, Filter{Anonymity: "elite"})
			require.NoError(t, err)
			require.Len(t, ps, 1)
			require.Equal(t, "elite", ps[0].ID)
		})
	}
}
