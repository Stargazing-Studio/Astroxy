package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAtomicSourceUpdates(t *testing.T) {
	for _, backend := range []string{"mem", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store
			var err error
			switch backend {
			case "mem":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "test.db"))
			case "sqlite":
				st, err = OpenSQLStore(driverSQLite, sqliteTempDSN(t))
			}
			require.NoError(t, err)
			defer st.Close()
			ctx := context.Background()
			original := Source{ID: "first", Name: "keep", Enabled: true}
			proxy := model.Proxy{ID: "node", SourceID: original.ID, Source: original.Name, Name: "operator name", Enabled: false, LastCheck: time.Now().UTC(), LatencyMs: 42}
			require.NoError(t, st.Save(ctx, proxy))
			other := model.Proxy{ID: "other", SourceID: "another", Source: original.Name}
			require.NoError(t, st.Save(ctx, other))
			require.NoError(t, st.SaveSource(ctx, original))
			require.NoError(t, st.SaveSource(ctx, Source{ID: "occupied", Name: "other"}))
			err = st.UpdateSource(ctx, "first", func(s *Source) error { s.ID = "occupied"; return nil })
			require.ErrorIs(t, err, ErrSourceConflict)
			got, err := st.GetSource(ctx, "first")
			require.NoError(t, err)
			assert.Equal(t, original, got)
			err = st.UpdateSource(ctx, "first", func(s *Source) error { s.Name = "rollback"; return errors.New("stop") })
			require.Error(t, err)
			got, err = st.GetSource(ctx, "first")
			require.NoError(t, err)
			assert.Equal(t, original, got)

			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					assert.NoError(t, st.UpdateSource(ctx, "first", func(s *Source) error { s.NodeCount++; return nil }))
				}()
			}
			wg.Wait()
			got, err = st.GetSource(ctx, "first")
			require.NoError(t, err)
			assert.Equal(t, 8, got.NodeCount)
			require.NoError(t, st.UpdateSource(ctx, "first", func(s *Source) error { s.ID = "renamed"; return nil }))
			proxy.SourceID = "renamed"
			migrated, err := st.Get(ctx, proxy.ID)
			require.NoError(t, err)
			assert.Equal(t, proxy, migrated)
			require.NoError(t, st.UpdateSource(ctx, "renamed", func(s *Source) error { s.Name = "new name"; return nil }))
			proxy.Source = "new name"
			migrated, err = st.Get(ctx, proxy.ID)
			require.NoError(t, err)
			assert.Equal(t, proxy, migrated)
			untouched, err := st.Get(ctx, other.ID)
			require.NoError(t, err)
			assert.Equal(t, other, untouched)
			_, err = st.GetSource(ctx, "first")
			require.ErrorIs(t, err, ErrSourceNotFound)
			require.NoError(t, st.DeleteSource(ctx, "renamed"))
			err = st.UpdateSource(ctx, "renamed", func(s *Source) error { s.NodeCount++; return nil })
			require.ErrorIs(t, err, ErrSourceNotFound)
		})
	}
}
