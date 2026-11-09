package config

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateRejectsDurationsThatOverflowAtRuntime(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("test values exceed a 32-bit configuration integer")
	}
	tooManySeconds := int64(1<<63-1)/int64(time.Second) + 1
	tooManyHours := int64(1<<63-1)/int64(time.Hour) + 1
	for _, tc := range []struct {
		name string
		set  func(*Config)
	}{
		{"checker.timeout_s", func(c *Config) { c.Checker.TimeoutS = int(tooManySeconds) }},
		{"scheduler.check_interval_s", func(c *Config) { c.Scheduler.CheckIntervalS = int(tooManySeconds) }},
		{"scheduler.fetch_interval_s", func(c *Config) { c.Scheduler.FetchIntervalS = int(tooManySeconds) }},
		{"scheduler.node_ttl_s", func(c *Config) { c.Scheduler.NodeTTLS = int(tooManySeconds) }},
		{"scheduler.reaper_interval_s", func(c *Config) { c.Scheduler.ReaperIntervalS = int(tooManySeconds) }},
		{"refresh_interval_h", func(c *Config) { c.RefreshIntervalH = int(tooManyHours) }},
		{"api.traffic_sample_interval_s", func(c *Config) { c.API.TrafficSampleIntervalS = int(tooManySeconds) }},
		{"api.read_timeout_s", func(c *Config) { c.API.ReadTimeoutS = int(tooManySeconds) }},
		{"geo.timeout_s", func(c *Config) { c.Geo.TimeoutS = int(tooManySeconds) }},
		{"entry.sticky.ttl_seconds", func(c *Config) { c.Entry.Sticky.TTLSeconds = int(tooManySeconds) }},
		{"sources[0].timeout_s", func(c *Config) { c.Sources = []SourceConfig{{TimeoutS: int(tooManySeconds)}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{}
			cfg.ApplyDefaults()
			tc.set(cfg)
			err := cfg.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.name)
		})
	}
}

func TestValidatePreservesLongSupportedDurationsAndZeroTTL(t *testing.T) {
	cfg := &Config{}
	cfg.ApplyDefaults()
	cfg.Checker.TimeoutS = 7200
	cfg.Scheduler.CheckIntervalS = 86400
	cfg.Scheduler.NodeTTLS = 0
	require.NoError(t, cfg.Validate())
	cfg.Scheduler.NodeTTLS = -1
	require.ErrorContains(t, cfg.Validate(), "node_ttl_s")
}
