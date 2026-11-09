package config

// Regression test for the R19 wiring upgrade hazard: auto_refresh and
// enable_geoip only became *effective* in this release. A config.yaml written
// before that omits both keys must still decode to true, or an upgrade would
// silently stop periodic fetching and geo resolution.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestOmittedWiredFlagsDecodeTrue(t *testing.T) {
	// A minimal pre-upgrade-style document: neither key present.
	const legacy = "auth:\n  password: admin\n"
	var c Config
	require.NoError(t, yaml.Unmarshal([]byte(legacy), &c))
	assert.True(t, c.AutoRefresh, "omitted auto_refresh must default true")
	assert.True(t, c.EnableGeoIP, "omitted enable_geoip must default true")
	assert.True(t, c.EnableMetrics, "omitted enable_metrics must default true")
}

func TestExplicitFalseSurvivesDecode(t *testing.T) {
	const explicit = "auto_refresh: false\nenable_geoip: false\n"
	var c Config
	require.NoError(t, yaml.Unmarshal([]byte(explicit), &c))
	assert.False(t, c.AutoRefresh, "an explicit false must not be clobbered")
	assert.False(t, c.EnableGeoIP, "an explicit false must not be clobbered")
}

func TestExplicitEmptyIPQualitySourcesStayDisabled(t *testing.T) {
	var cfg Config
	require.NoError(t, yaml.Unmarshal([]byte("ip_quality:\n  asn_sources: []\n  vpn_sources: []\n  tor_sources: []\n"), &cfg))
	cfg.ApplyDefaults()
	assert.Empty(t, cfg.IPQuality.ASNSources)
	assert.Empty(t, cfg.IPQuality.VPNSources)
	assert.Empty(t, cfg.IPQuality.TorSources)
	data, err := yaml.Marshal(&cfg)
	require.NoError(t, err)
	var reloaded Config
	require.NoError(t, yaml.Unmarshal(data, &reloaded))
	reloaded.ApplyDefaults()
	assert.Empty(t, reloaded.IPQuality.ASNSources)
	assert.Empty(t, reloaded.IPQuality.VPNSources)
	assert.Empty(t, reloaded.IPQuality.TorSources)

	var legacy Config
	legacy.ApplyDefaults()
	assert.NotEmpty(t, legacy.IPQuality.ASNSources)
	assert.NotEmpty(t, legacy.IPQuality.VPNSources)
	assert.NotEmpty(t, legacy.IPQuality.TorSources)
}
