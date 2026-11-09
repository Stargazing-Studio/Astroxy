package checker

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestSetTimeoutSRepricesBudget verifies R19 item 2 at the checker level: the
// runtime setter replaces the request timeout and re-derives the dial/probe/
// echo sub-timeouts New would have produced, and ignores a non-positive value.
func TestSetTimeoutSRepricesBudget(t *testing.T) {
	c := New(4, 5, "http://example.com/generate_204", 1024)

	start := c.timeoutSnapshot()
	require.Equal(t, 5*time.Second, start.request)

	c.SetTimeoutS(20)
	ts := c.timeoutSnapshot()
	require.Equal(t, 20*time.Second, ts.request)
	require.Equal(t, 3*time.Second, ts.dial, "dial is capped at the 3s ceiling")
	require.Equal(t, 12*time.Second, ts.probe, "probe gets 3/5 of the request budget")
	require.Equal(t, 8*time.Second, ts.echo, "echo gets 2/5 of the request budget")
	require.Equal(t, 8*time.Second, ts.measure(), "measure is request minus probe")

	// A non-positive value must not disable the timeouts.
	c.SetTimeoutS(0)
	require.Equal(t, 20*time.Second, c.timeoutSnapshot().request)
}
