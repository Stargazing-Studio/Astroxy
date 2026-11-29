package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestProbeMergeStabilityPreservesHistoryAndRejectsOldSamples(t *testing.T) {
	at := time.Now().Add(-time.Minute)
	cur := model.Proxy{Enabled: true, LastCheck: at}
	cur.RecordStability(at, true)
	probed := cur
	probed.Alive = false
	probed.LastCheck = at.Add(time.Second)
	merged := mergeProbeInto(cur, probed)
	require.Equal(t, 2, merged.Stability.Summary(time.Now()).Samples)
	require.Equal(t, 1, cur.Stability.Summary(time.Now()).Samples)
	older := mergeProbeInto(merged, cur)
	require.Equal(t, 2, older.Stability.Summary(time.Now()).Samples)
	dto := toNodeDTO(merged)
	require.Equal(t, 1, dto.Stability.Transitions)
	invalidateNodeHealth(&merged)
	require.Nil(t, merged.Stability)
}
