package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// TestProbeWritebackSerializesAgainstSaveFetched proves persistCheckedBatch
// takes the shared node write guard: while a fetch holds it, the check writeback
// must block instead of reading a pre-fetch snapshot and reverting
// Raw/Transport/Name on its way out.
func TestProbeWritebackSerializesAgainstSaveFetched(t *testing.T) {
	st := store.NewMemStore()
	p := model.Proxy{ID: "n1", Host: "192.0.2.1", Port: 8080, Scheme: "http",
		Enabled: true, Alive: true, Status: model.StatusHealthy, Raw: "192.0.2.1:8080"}
	require.NoError(t, st.Save(context.Background(), p))
	s := New(nil, &fakeChecker{}, st, Config{})

	s.nodeWriteGuard.Lock()
	done := make(chan error, 1)
	go func() { done <- s.persistCheckedBatch(context.Background(), []model.Proxy{p}) }()

	select {
	case <-done:
		s.nodeWriteGuard.Unlock()
		t.Fatal("persistCheckedBatch completed while the node write guard was held; writeback is unserialized")
	case <-time.After(100 * time.Millisecond):
	}
	s.nodeWriteGuard.Unlock()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("persistCheckedBatch did not proceed after the guard was released")
	}
}

// TestMergeCheckResultDoesNotRegressExpiry: ExpiresAt is list-time state the
// checker never sets, so merging a check snapshot must not roll back a later
// expiry a concurrent fetch committed.
func TestMergeCheckResultDoesNotRegressExpiry(t *testing.T) {
	now := time.Now()
	cur := model.Proxy{ID: "n", Enabled: true, ExpiresAt: now.Add(time.Hour)}

	got := mergeCheckResult(cur, model.Proxy{ID: "n", Enabled: true, ExpiresAt: now.Add(time.Minute)})
	assert.Equal(t, cur.ExpiresAt, got.ExpiresAt, "stale list-time TTL rolled back a newer expiry")

	got = mergeCheckResult(cur, model.Proxy{ID: "n", Enabled: true, ExpiresAt: now.Add(2 * time.Hour)})
	assert.Equal(t, now.Add(2*time.Hour), got.ExpiresAt, "newer TTL was not applied")

	never := mergeCheckResult(model.Proxy{ID: "n", Enabled: true}, model.Proxy{ID: "n", Enabled: true, ExpiresAt: now.Add(time.Hour)})
	assert.True(t, never.ExpiresAt.IsZero(), "manual (never-expiring) node was given an expiry")
}
