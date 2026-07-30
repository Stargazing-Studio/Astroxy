package logbuf

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAppendAndList verifies entries are returned newest-first.
func TestAppendAndList(t *testing.T) {
	b := New(0)
	b.Append("info", "first")
	b.Append("warn", "second")
	b.Append("error", "third")
	assert.Equal(t, 3, b.Len())
	out := b.List(0, "", "")
	require.Len(t, out, 3)
	assert.Equal(t, "third", out[0].Message)
	assert.Equal(t, "first", out[2].Message)
	assert.NotZero(t, out[0].ID)
}

// TestLevelFilter verifies the level argument narrows results.
func TestLevelFilter(t *testing.T) {
	b := New(0)
	b.Append("info", "a")
	b.Append("warn", "b")
	b.Append("error", "c")
	out := b.List(0, "warn", "")
	require.Len(t, out, 1)
	assert.Equal(t, "b", out[0].Message)
	// "all" means no filter.
	out = b.List(0, "all", "")
	assert.Len(t, out, 3)
}

// TestSearch verifies case-insensitive substring filtering.
func TestSearch(t *testing.T) {
	b := New(0)
	b.Append("info", "Connection Timeout to host")
	b.Append("info", "Connection Refused")
	out := b.List(0, "", "timeout")
	require.Len(t, out, 1)
	assert.Contains(t, out[0].Message, "Timeout")
}

// TestRingEviction verifies the oldest entry is dropped past capacity.
func TestRingEviction(t *testing.T) {
	b := New(3)
	for i := 0; i < 5; i++ {
		b.Append("info", "msg")
	}
	assert.Equal(t, 3, b.Len())
}

// TestEmptyLevelDefaults verifies an empty level defaults to info.
func TestEmptyLevelDefaults(t *testing.T) {
	b := New(0)
	e := b.Append("", "x")
	assert.Equal(t, "info", e.Level)
}

// TestLimitClamps verifies limit bounds the result.
func TestLimitClamps(t *testing.T) {
	b := New(0)
	for i := 0; i < 5; i++ {
		b.Append("info", "x")
	}
	out := b.List(2, "", "")
	assert.Len(t, out, 2)
}

// TestExplicitTimestamp verifies a supplied timestamp is honored.
func TestExplicitTimestamp(t *testing.T) {
	b := New(0)
	ts := time.Unix(1_000_000, 0)
	e := b.Append("info", "x", ts)
	assert.Equal(t, ts, e.Time)
}

// TestIDsAreMonotonic verifies assigned ids are strictly increasing.
func TestIDsAreMonotonic(t *testing.T) {
	b := New(0)
	a := b.Append("info", "1")
	c := b.Append("info", "2")
	assert.Less(t, a.ID, c.ID)
}
