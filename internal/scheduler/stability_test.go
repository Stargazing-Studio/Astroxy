package scheduler

import (
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestScheduledMergeAndSourceRefreshPreserveStability(t *testing.T) {
	at := time.Now().Add(-time.Minute)
	cur := model.Proxy{Enabled: true, LastCheck: at}
	cur.RecordStability(at, false)
	checked := cur
	checked.LastCheck = at.Add(time.Second)
	checked.Alive = true
	merged := mergeCheckResult(cur, checked)
	require.Equal(t, 2, merged.Stability.Summary(time.Now()).Samples)
	var fresh model.Proxy
	preserveStoredState(&fresh, merged, 0, time.Now(), true)
	require.Equal(t, merged.Stability, fresh.Stability)
	require.Equal(t, 1, cur.Stability.Summary(time.Now()).Samples)
}
