package main

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
)

func TestTrafficPublisherSeparatesCumulativeBytesAndIdleSpeed(t *testing.T) {
	var second atomic.Int64
	second.Store(time.Now().Unix())
	m := metrics.New(0).WithClock(func() time.Time { return time.Unix(second.Load(), 0) })
	m.RecordTraffic("node", 1000, 2000)
	bus := eventbus.New()
	events, off := bus.Subscribe()
	defer off()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTrafficPublisher(ctx, bus, m, 1)
	for i := 0; i < 2; i++ {
		select {
		case event := <-events:
			assert.EqualValues(t, 1000, event.Upload)
			assert.EqualValues(t, 2000, event.Download)
			require.NotNil(t, event.CurrentUploadSpeed)
			require.NotNil(t, event.CurrentDownloadSpeed)
			if i == 0 {
				assert.Equal(t, 200.0, *event.CurrentUploadSpeed)
				assert.Equal(t, 400.0, *event.CurrentDownloadSpeed)
			} else {
				assert.Zero(t, *event.CurrentUploadSpeed)
				assert.Zero(t, *event.CurrentDownloadSpeed)
				data, err := json.Marshal(event)
				require.NoError(t, err)
				assert.Contains(t, string(data), `"currentUploadSpeed":0`)
				assert.Contains(t, string(data), `"currentDownloadSpeed":0`)
			}
			second.Add(10)
		case <-time.After(3 * time.Second):
			t.Fatal("traffic sample missing")
		}
	}
}
