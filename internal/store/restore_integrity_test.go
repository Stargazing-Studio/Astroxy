package store

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func TestBoltRestoreRejectsInvalidRecordsBeforeReplacingData(t *testing.T) {
	for _, table := range []string{"proxies", "sources", "users", "sessions"} {
		for _, invalid := range []string{"truncated", "null", "wrong-type", "wrong-id", "nested"} {
			if table == "sessions" && invalid == "wrong-id" {
				continue
			}
			t.Run(table+"/"+invalid, func(t *testing.T) {
				source, err := OpenBoltStore(filepath.Join(t.TempDir(), "source.db"))
				require.NoError(t, err)
				defer source.Close()
				require.NoError(t, source.(*bboltStore).db.Update(func(tx *bbolt.Tx) error {
					bucket := tx.Bucket([]byte(table))
					if invalid == "nested" {
						_, err := bucket.CreateBucket([]byte("record"))
						return err
					}
					value := map[string]string{"truncated": `{"ID":`, "null": "null", "wrong-type": `[]`, "wrong-id": `{"id":"different"}`}[invalid]
					return bucket.Put([]byte("record"), []byte(value))
				}))
				var snapshot bytes.Buffer
				require.NoError(t, source.Backup(context.Background(), &snapshot))
				live, err := OpenBoltStore(filepath.Join(t.TempDir(), "live.db"))
				require.NoError(t, err)
				defer live.Close()
				require.NoError(t, live.Save(context.Background(), model.Proxy{ID: "keep"}))
				require.Error(t, live.Restore(context.Background(), &snapshot))
				_, err = live.Get(context.Background(), "keep")
				require.NoError(t, err)
			})
		}
	}
}

func TestRestoreCancellationPreservesData(t *testing.T) {
	for _, backend := range []string{"mem", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store = NewMemStore()
			var err error
			switch backend {
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "live.db"))
			case "sqlite":
				st, err = OpenSQLStore(driverSQLite, sqliteTempDSN(t))
			}
			require.NoError(t, err)
			defer st.Close()
			var snapshot bytes.Buffer
			require.NoError(t, st.Backup(context.Background(), &snapshot))
			require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "keep"}))
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			require.ErrorIs(t, st.Restore(ctx, &snapshot), context.Canceled)
			_, err = st.Get(context.Background(), "keep")
			require.NoError(t, err)
		})
	}
}

func BenchmarkBoltRestore(b *testing.B) {
	st, err := OpenBoltStore(filepath.Join(b.TempDir(), "restore.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	nodes := make([]model.Proxy, 10000)
	for i := range nodes {
		nodes[i] = model.Proxy{ID: fmt.Sprintf("node-%05d", i), Host: "proxy.example.test", Port: 1080, Scheme: model.SchemeSocks5, Enabled: true, Raw: strings.Repeat("x", 512)}
	}
	if err := st.BulkSave(context.Background(), nodes); err != nil {
		b.Fatal(err)
	}
	var snapshot bytes.Buffer
	if err := st.Backup(context.Background(), &snapshot); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(snapshot.Len()))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := st.Restore(context.Background(), bytes.NewReader(snapshot.Bytes())); err != nil {
			b.Fatal(err)
		}
	}
}
