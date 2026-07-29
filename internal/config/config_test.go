package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// validYAML is a fully-specified config used to verify parsing round-trips.
const validYAML = `
sources:
  - name: free-list
    type: listparser
    url: https://example.com/list.txt
    enabled: true
    scheme: http
  - name: geonode
    type: geonode
    url: https://proxylist.geonode.com/api/proxy-list?limit=10
    enabled: true
checker:
  concurrency: 8
  timeout_s: 5
  speedtest_url: http://example.com/get
  download_bytes: 4096
scheduler:
  fetch_interval_s: 120
  check_interval_s: 60
store:
  path: data/test.db
api:
  addr: 127.0.0.1:9090
geo:
  mmdb_path: data/GeoLite2.mmdb
  online_url: http://ip-api.com/json/%s
  timeout_s: 3
user_agent: TestAgent/1.0
`

// writeConfig writes content to a temp file and returns its path.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

// TestLoadOK parses a valid config and checks that fields are populated and
// defaults are applied where omitted.
func TestLoadOK(t *testing.T) {
	p := writeConfig(t, validYAML)
	cfg, err := Load(p)
	require.NoError(t, err)
	require.NotNil(t, cfg)

	assert.Equal(t, "TestAgent/1.0", cfg.UserAgent)
	assert.Equal(t, 8, cfg.Checker.Concurrency)
	assert.Equal(t, 5, cfg.Checker.TimeoutS)
	assert.Equal(t, "http://example.com/get", cfg.Checker.SpeedtestURL)
	assert.Equal(t, 4096, cfg.Checker.DownloadBytes)
	require.Len(t, cfg.Sources, 2)
	assert.Equal(t, "free-list", cfg.Sources[0].Name)
	assert.Equal(t, "http", cfg.Sources[0].Scheme)
	assert.Equal(t, "geonode", cfg.Sources[1].Type)
	assert.Equal(t, "127.0.0.1:9090", cfg.API.Addr)
	assert.Equal(t, "data/GeoLite2.mmdb", cfg.Geo.MMDBPath)
}

// TestLoadDefaults verifies that omitted fields fall back to defaults.
func TestLoadDefaults(t *testing.T) {
	p := writeConfig(t, "sources: []\n")
	cfg, err := Load(p)
	require.NoError(t, err)
	require.NotNil(t, cfg)

	assert.Equal(t, "ProxyPool/1.0", cfg.UserAgent)
	assert.Equal(t, 50, cfg.Checker.Concurrency)
	assert.Equal(t, 10, cfg.Checker.TimeoutS)
	assert.Equal(t, "http://httpbin.org/get", cfg.Checker.SpeedtestURL)
	assert.Equal(t, 1024*1024, cfg.Checker.DownloadBytes)
	assert.Equal(t, 600, cfg.Scheduler.FetchIntervalS)
	assert.Equal(t, 300, cfg.Scheduler.CheckIntervalS)
	assert.Equal(t, "data/proxypool.db", cfg.Store.Path)
	assert.Equal(t, "127.0.0.1:8080", cfg.API.Addr)
	assert.Equal(t, "http://ip-api.com/json/%s", cfg.Geo.OnlineURL)
}

// TestLoadMissingFile ensures a missing file path produces a non-nil error.
func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	assert.Error(t, err)
}

// TestLoadBadYAML ensures malformed YAML surfaces a parse error.
func TestLoadBadYAML(t *testing.T) {
	p := writeConfig(t, "checker: { concurrency: notanint\n")
	_, err := Load(p)
	assert.Error(t, err)
}

// TestValidateErrors exercises the per-field validation rules.
func TestValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "source missing name",
			yaml: "sources:\n  - type: listparser\n    url: http://x\n    enabled: true\n",
		},
		{
			name: "source missing type",
			yaml: "sources:\n  - name: x\n    url: http://x\n    enabled: true\n",
		},
		{
			name: "listparser missing url",
			yaml: "sources:\n  - name: x\n    type: listparser\n    enabled: true\n",
		},
		{
			name: "bad concurrency",
			yaml: "checker:\n  concurrency: -1\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeConfig(t, tc.yaml)
			_, err := Load(p)
			assert.Error(t, err)
		})
	}
}

// TestDisabledSourceNoURL ensures a disabled source without a URL does not
// trigger a validation error.
func TestDisabledSourceNoURL(t *testing.T) {
	p := writeConfig(t, "sources:\n  - name: x\n    type: listparser\n    enabled: false\n")
	cfg, err := Load(p)
	require.NoError(t, err)
	require.NotNil(t, cfg)
}

// TestIntervals confirms the duration helpers convert seconds to durations.
func TestIntervals(t *testing.T) {
	p := writeConfig(t, validYAML)
	cfg, err := Load(p)
	require.NoError(t, err)
	assert.Equal(t, 120*time.Second, cfg.FetchInterval())
	assert.Equal(t, 60*time.Second, cfg.CheckInterval())
}
