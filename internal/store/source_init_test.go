package store

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitializedSourcesStayEmptyAfterDeleteAndRestore(t *testing.T) {
	for _, backend := range []string{"mem", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "store.db")
			open := func() Store {
				var st Store
				var err error
				switch backend {
				case "mem":
					st = NewMemStore()
				case "bbolt":
					st, err = OpenBoltStore(path)
				case "sqlite":
					st, err = OpenSQLStore(driverSQLite, path)
				}
				require.NoError(t, err)
				return st
			}
			ctx := context.Background()
			src := Source{ID: "seed", Name: "seed", Enabled: true}
			st := open()
			require.NoError(t, st.InitSources(ctx, []Source{src}))
			got, err := st.ListSources(ctx)
			require.NoError(t, err)
			require.Len(t, got, 1)
			require.NoError(t, st.DeleteSource(ctx, src.ID))
			if backend != "mem" {
				require.NoError(t, st.Close())
				st = open()
			}
			require.NoError(t, st.InitSources(ctx, []Source{src}))
			got, err = st.ListSources(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)
			var backup bytes.Buffer
			require.NoError(t, st.Backup(ctx, &backup))
			require.NoError(t, st.SaveSource(ctx, src))
			require.NoError(t, st.Restore(ctx, &backup))
			require.NoError(t, st.InitSources(ctx, []Source{src}))
			got, err = st.ListSources(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)
			require.NoError(t, st.Close())
		})
	}
}

func TestSourceInitializationPreservesExistingRecordsAndIsAtomic(t *testing.T) {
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
			src := Source{ID: "seed"}
			require.ErrorIs(t, st.InitSources(ctx, []Source{src, {}}), ErrEmptySourceID)
			got, err := st.ListSources(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)
			legacy := Source{ID: "existing", Name: "keep", Enabled: false, NodeCount: 123}
			require.NoError(t, st.SaveSource(ctx, legacy))
			require.NoError(t, st.InitSources(ctx, []Source{src}))
			got, err = st.ListSources(ctx)
			require.NoError(t, err)
			assert.Equal(t, []Source{legacy}, got)
			require.NoError(t, st.DeleteSource(ctx, legacy.ID))
			require.NoError(t, st.InitSources(ctx, []Source{src}))
			got, err = st.ListSources(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	}
}
