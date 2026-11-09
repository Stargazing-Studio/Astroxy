package latency

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// R23: per-node latency samples must be independent — two candidates for the
// same domain must not read one shared value.
func TestReviewPerNodeLatencyHasNodeDimension(t *testing.T) {
	tbl := NewTable(0, 0)
	now := time.Now().UnixNano()

	tbl.RecordLatency("a", "1.1.1.1", "www.example.com", 10, now)
	tbl.RecordLatency("b", "2.2.2.2", "www.example.com", 500, now)

	va, okA := tbl.LookupForNode("a", "1.1.1.1", "www.example.com", now)
	requireOK(t, okA, "node a record missing")
	vb, okB := tbl.LookupForNode("b", "2.2.2.2", "www.example.com", now)
	requireOK(t, okB, "node b record missing")

	assert.Equal(t, 10, va)
	assert.Equal(t, 500, vb)
	assert.NotEqual(t, va, vb, "node dimension collapsed to one shared value")

	// Unknown node has no record (falls back to the scoring chain).
	_, okC := tbl.LookupForNode("c", "3.3.3.3", "www.example.com", now)
	assert.False(t, okC)
}

// A sample written under one egress IP stays reachable after the node's exit IP
// changes, so a rotated IP does not lose the node's domain history.
func TestReviewPerNodeLatencySurvivesEgressIPChange(t *testing.T) {
	tbl := NewTable(0, 0)
	now := time.Now().UnixNano()
	tbl.RecordLatency("a", "1.1.1.1", "www.example.com", 42, now)
	v, ok := tbl.LookupForNode("a", "9.9.9.9", "www.example.com", now)
	requireOK(t, ok, "sample lost when egress IP changed")
	assert.Equal(t, 42, v)
}

func requireOK(t *testing.T, ok bool, msg string) {
	t.Helper()
	if !ok {
		t.Fatal(msg)
	}
}
