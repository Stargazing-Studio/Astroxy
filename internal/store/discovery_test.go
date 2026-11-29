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

func TestDiscoveryMigrationFilterAndBackup(t *testing.T) {
	for _, backend := range []string{"memory", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store
			var err error
			switch backend {
			case "memory":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "pool.db"))
			case "sqlite":
				st, err = OpenSQLStore("sqlite", sqliteTempDSN(t))
			}
			require.NoError(t, err)
			defer st.Close()
			ctx := context.Background()
			now := time.Now().UTC()
			p := model.Proxy{ID: "node", SourceID: "primary", Source: "Primary"}
			p.RecordDiscovery("secondary", "Secondary", now)
			require.NoError(t, st.Save(ctx, p))
			require.NoError(t, st.SaveSource(ctx, Source{ID: "secondary", Name: "Secondary"}))
			require.NoError(t, st.UpdateSource(ctx, "secondary", func(s *Source) error {
				s.ID = "renamed"
				s.Name = "Renamed"
				s.LastYield = SourceYield{New: 4, At: now}
				return nil
			}))
			old, err := st.List(ctx, Filter{SourceID: "secondary"})
			require.NoError(t, err)
			require.Empty(t, old)
			nodes, err := st.List(ctx, Filter{SourceID: "renamed"})
			require.NoError(t, err)
			require.Len(t, nodes, 1)
			require.Equal(t, "primary", nodes[0].SourceID)
			var snapshot bytes.Buffer
			require.NoError(t, st.Backup(ctx, &snapshot))
			require.NoError(t, st.Delete(ctx, "node"))
			require.NoError(t, st.Restore(ctx, &snapshot))
			p, err = st.Get(ctx, "node")
			require.NoError(t, err)
			require.True(t, p.DiscoveredBy("renamed"))
			src, err := st.GetSource(ctx, "renamed")
			require.NoError(t, err)
			require.Equal(t, 4, src.LastYield.New)
		})
	}
}
