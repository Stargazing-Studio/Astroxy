package metrics

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestRecentForwardExpiresWithoutChangingLifetimeCounts(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	m := New(0).WithClock(func() time.Time { return now })
	m.RecordSuccess("a")
	m.RecordFailure("a")
	require.Equal(t, now, m.RecentForward("a").Since)
	now = now.Add(14 * time.Minute)
	m.RecordSuccess("a")
	r := m.RecentForward("a")
	require.EqualValues(t, 2, r.Success)
	require.EqualValues(t, 1, r.Failure)
	now = now.Add(time.Minute)
	r = m.RecentForward("a")
	require.EqualValues(t, 1, r.Success)
	require.Zero(t, r.Failure)
	require.EqualValues(t, 2, m.Snapshot("a").SuccessCount)
	require.EqualValues(t, 1, m.Snapshot("a").FailureCount)
	require.Zero(t, m.RecentForward("unseen").Success)
	require.Equal(t, now, m.RecentForward("unseen").Since)
}
