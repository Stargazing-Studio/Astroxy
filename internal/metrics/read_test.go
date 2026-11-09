package metrics

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestReadingUnusedNodeDoesNotAllocateCounters(t *testing.T) {
	m := New(0)
	assert.Equal(t, NodeSnapshot{ID: "absent"}, m.Snapshot("absent"))
	assert.Zero(t, m.Active("absent"))
	assert.Empty(t, m.AllSnapshots())
}

func TestCurrentRatesUseElapsedWindowAndExpireWhenIdle(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	clock := &fakeClock{now: start}
	m := newTestMetrics(0, clock)
	m.RecordTraffic("node", 1000, 2000)
	clock.set(start.Add(time.Second))
	m.RecordTraffic("node", 1000, 3000)
	upload, download := m.CurrentSpeeds()
	assert.Equal(t, 400.0, upload)
	assert.Equal(t, 1000.0, download)
	clock.set(start.Add(6 * time.Second))
	upload, download = m.CurrentSpeeds()
	assert.Zero(t, upload)
	assert.Zero(t, download)
	u, d := m.Totals()
	assert.EqualValues(t, 2000, u)
	assert.EqualValues(t, 5000, d)
}
