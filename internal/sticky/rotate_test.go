package sticky

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRotateAtomicConflictAndPersistence(t *testing.T) {
	storage, err := OpenBoltLeaseStore(filepath.Join(t.TempDir(), "leases.db"))
	require.NoError(t, err)
	defer storage.Close()
	table := NewLeaseTableWithStore(storage)
	now := time.Now().UnixNano()
	table.CreateLease("client", Lease{NodeID: "old", EgressIP: "1.1.1.1", ExpiryNs: now + int64(time.Hour)})
	before, _ := table.GetLease("client")
	_, err = table.Rotate("client", before.ID, 0, "x", []Node{{ID: "unknown"}, {ID: "same", EgressIP: "1.1.1.1"}}, now)
	require.ErrorIs(t, err, ErrRotateConflict)
	unchanged, _ := table.GetLease("client")
	require.Equal(t, before, unchanged)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for _, token := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := table.Rotate("client", before.ID, 0, token, []Node{{ID: "new", EgressIP: "8.8.8.8"}}, now)
			if e == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, wins.Load())
	require.Zero(t, table.Stats().Count("1.1.1.1"))
	require.EqualValues(t, 1, table.Stats().Count("8.8.8.8"))
	require.NoError(t, table.PersistDirty(context.Background()))
	restored := NewLeaseTableWithStore(storage)
	require.NoError(t, restored.Restore(context.Background()))
	got, _ := restored.GetLease("client")
	require.Equal(t, before.ID, got.ID)
	require.EqualValues(t, 1, got.Generation)
	view := &staticView{nodes: []Node{{ID: "fresh", EgressIP: "9.9.9.9"}}}
	_, err = table.DecideStickyLease(view, "client", "a.com", now+int64(2*time.Hour), int64(time.Hour), firstPick())
	require.NoError(t, err)
	_, err = table.Rotate("client", before.ID, 1, "stale", view.nodes, now+int64(2*time.Hour))
	require.ErrorIs(t, err, ErrRotateConflict)
}
