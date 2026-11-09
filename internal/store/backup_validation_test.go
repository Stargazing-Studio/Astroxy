package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

type interruptedSnapshot struct{}

func (interruptedSnapshot) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestRestoreRejectsTrailingDataAndInterruptedUpload(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"mem", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store = NewMemStore()
			if backend == "sqlite" {
				var err error
				st, err = OpenSQLStore(driverSQLite, sqliteTempDSN(t))
				require.NoError(t, err)
				t.Cleanup(func() { _ = st.Close() })
			}
			body := `{"proxies":{},"sources":{},"users":{}}`
			for _, suffix := range []io.Reader{strings.NewReader("{}"), strings.NewReader("garbage"), interruptedSnapshot{}} {
				require.NoError(t, st.Save(ctx, model.Proxy{ID: "keep"}))
				err := st.Restore(ctx, io.MultiReader(strings.NewReader(body), suffix))
				require.Error(t, err)
				_, err = st.Get(ctx, "keep")
				require.NoError(t, err)
			}
			require.NoError(t, st.Restore(ctx, strings.NewReader(body+"\n \t")))
			_, err := st.Get(ctx, "keep")
			require.True(t, errors.Is(err, ErrNotFound))
		})
	}
}

type backupWriteFunc func([]byte) (int, error)

func (f backupWriteFunc) Write(p []byte) (int, error) { return f(p) }

func TestSQLBackupReleasesTransactionBeforeWriting(t *testing.T) {
	st, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	st.(*sqlStore).db.SetMaxOpenConns(1)
	var snapshot bytes.Buffer
	err = st.Backup(context.Background(), backupWriteFunc(func(p []byte) (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := st.Save(ctx, model.Proxy{ID: "after-snapshot"}); err != nil {
			return 0, err
		}
		return snapshot.Write(p)
	}))
	require.NoError(t, err)
	restored := NewMemStore()
	require.NoError(t, restored.Restore(context.Background(), &snapshot))
	_, err = restored.Get(context.Background(), "after-snapshot")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = st.Get(context.Background(), "after-snapshot")
	require.NoError(t, err)
}

func TestSQLBackupRejectsCorruptRecords(t *testing.T) {
	for _, table := range []string{"proxies", "sources", "users", "sessions"} {
		t.Run(table, func(t *testing.T) {
			st, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			db := st.(*sqlStore).db
			_, err = db.Exec("INSERT INTO "+table+" (id, data) VALUES (?, ?)", "corrupt", []byte(`{"truncated":`))
			require.NoError(t, err)
			var snapshot bytes.Buffer
			require.Error(t, st.Backup(context.Background(), &snapshot))
			require.Empty(t, snapshot.Bytes())
		})
	}
}

func TestSQLBackupUsesConsistentSnapshot(t *testing.T) {
	st, recorder := newRecordingStore(t, "backup_snapshot_isolation")
	require.NoError(t, st.Backup(context.Background(), io.Discard))
	options := recorder.recordedBeginTx()
	require.Len(t, options, 1)
	require.Equal(t, driver.IsolationLevel(sql.LevelRepeatableRead), options[0].Isolation)
}
