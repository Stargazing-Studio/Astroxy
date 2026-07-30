package metrics

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// controllable clock for the time-series tests.
type fakeClock struct{ now time.Time }

func (f *fakeClock) set(t time.Time) { f.now = t }
func (f *fakeClock) nowFn() time.Time { return f.now }

// newTestMetrics builds a Metrics with a controllable clock.
func newTestMetrics(seriesBuckets int, clk *fakeClock) *Metrics {
	return New(seriesBuckets).WithClock(clk.nowFn)
}

// TestRecordTraffic verifies per-node and total counters update together.
func TestRecordTraffic(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	m.RecordTraffic("n1", 100, 200)
	m.RecordTraffic("n1", 50, 30)
	snap := m.Snapshot("n1")
	assert.Equal(t, uint64(150), snap.Upload)
	assert.Equal(t, uint64(230), snap.Download)
	up, down := m.Totals()
	assert.Equal(t, uint64(150), up)
	assert.Equal(t, uint64(230), down)
}

// TestRecordSuccessFailure verifies the success/failure counters and fail streak.
func TestRecordSuccessFailure(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	streak1 := m.RecordFailure("n1")
	assert.Equal(t, int64(1), streak1)
	streak2 := m.RecordFailure("n1")
	assert.Equal(t, int64(2), streak2)
	m.RecordSuccess("n1")
	assert.Equal(t, int64(0), m.FailStreak("n1"))
	snap := m.Snapshot("n1")
	assert.Equal(t, int64(2), snap.FailureCount)
	assert.Equal(t, int64(1), snap.SuccessCount)
}

// TestActiveConnections verifies inc/dec and the Active read.
func TestActiveConnections(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	m.IncActive("n1")
	m.IncActive("n1")
	m.DecActive("n1")
	assert.Equal(t, int64(1), m.Active("n1"))
}

// TestTrafficSeries verifies the per-hour buckets accumulate and zero-pad.
func TestTrafficSeries(t *testing.T) {
	base := time.Unix(1_700_000_000, 0).Truncate(time.Hour)
	clk := &fakeClock{now: base}
	m := newTestMetrics(10, clk)
	// Two samples in the same hour accumulate.
	m.RecordTraffic("n1", 100, 200)
	m.RecordTraffic("n1", 10, 20)
	// Advance one hour.
	clk.set(base.Add(time.Hour))
	m.RecordTraffic("n1", 5, 7)

	// Ask for 3 hours; the series returns 3 hourly buckets.
	out := m.TrafficSeries(3)
	require.Len(t, out, 3)
	assert.Equal(t, base.Add(time.Hour), out[2].Timestamp)
	assert.Equal(t, uint64(5), out[2].Upload)
	assert.Equal(t, uint64(7), out[2].Download)
	assert.Equal(t, base, out[1].Timestamp)
	assert.Equal(t, uint64(110), out[1].Upload)
	assert.Equal(t, uint64(220), out[1].Download)
	assert.Equal(t, base.Add(-time.Hour), out[0].Timestamp)
	assert.Equal(t, uint64(0), out[0].Upload)
}

// TestTrafficSeriesZeroHours verifies default 24h window.
func TestTrafficSeriesZeroHours(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	out := m.TrafficSeries(0)
	assert.Len(t, out, 24)
}

// TestAllSnapshots verifies deterministic ordering and multiple nodes.
func TestAllSnapshots(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	m.RecordTraffic("b", 1, 2)
	m.RecordTraffic("a", 3, 4)
	snaps := m.AllSnapshots()
	require.Len(t, snaps, 2)
	assert.Equal(t, "a", snaps[0].ID)
}

// TestCurrentSpeeds verifies the EWMA aggregate is non-negative.
func TestCurrentSpeeds(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	m.RecordTraffic("n1", 1000, 2000)
	up, down := m.CurrentSpeeds()
	assert.GreaterOrEqual(t, up, 0.0)
	assert.Greater(t, down, 0.0)
}

// TestReset verifies Reset clears all counters.
func TestReset(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	m.RecordTraffic("n1", 10, 20)
	m.Reset()
	up, down := m.Totals()
	assert.Equal(t, uint64(0), up)
	assert.Equal(t, uint64(0), down)
	assert.Equal(t, 0, len(m.AllSnapshots()))
}

// TestRemoveNode verifies a deleted node's counters are dropped.
func TestRemoveNode(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	m.RecordTraffic("n1", 10, 20)
	m.RemoveNode("n1")
	assert.Empty(t, m.AllSnapshots())
}

// TestRecordTrafficNoOp verifies zero bytes is a no-op.
func TestRecordTrafficNoOp(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	m := newTestMetrics(10, clk)
	m.RecordTraffic("n1", 0, 0)
	up, down := m.Totals()
	assert.Equal(t, uint64(0), up)
	assert.Equal(t, uint64(0), down)
}
