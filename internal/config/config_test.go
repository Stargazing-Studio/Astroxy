package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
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

	assert.Equal(t, "Astroxy/1.0", cfg.UserAgent)
	assert.Equal(t, 50, cfg.Checker.Concurrency)
	assert.Equal(t, 8, cfg.Checker.TimeoutS)
	assert.Equal(t, "http://www.gstatic.com/generate_204", cfg.Checker.SpeedtestURL)
	assert.Equal(t, 256*1024, cfg.Checker.DownloadBytes)
	assert.Equal(t, 600, cfg.Scheduler.FetchIntervalS)
	assert.Equal(t, 300, cfg.Scheduler.CheckIntervalS)
	assert.Equal(t, "data/astroxy.db", cfg.Store.Path)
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

// TestV2Defaults verifies the v2 settings defaults are applied.
func TestV2Defaults(t *testing.T) {
	p := writeConfig(t, "sources: []\n")
	cfg, err := Load(p)
	require.NoError(t, err)
	assert.Equal(t, "admin", cfg.Auth.Password)
	assert.Equal(t, "round-robin", cfg.Strategy)
	assert.Equal(t, 3, cfg.UnhealthyThreshold)
	assert.True(t, cfg.AutoBlacklist)
	assert.Equal(t, 6, cfg.RefreshIntervalH)
	assert.Equal(t, "Astroxy", cfg.SystemName)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.True(t, cfg.EnableMetrics)
	assert.Equal(t, "maxmind", cfg.GeoIPDatabase)
	assert.Equal(t, "0.0.0.0", cfg.Entry.BindAddress)
}

// TestBooleanDefaultsExplicitFalse verifies that the three "default true"
// booleans (auto_blacklist, enable_metrics, refresh_on_startup) respect an
// explicit "false" in the YAML. Previously ApplyDefaults forced them to true
// unconditionally, clobbering an operator's explicit opt-out.
func TestBooleanDefaultsExplicitFalse(t *testing.T) {
	yaml := "sources: []\n" +
		"auto_blacklist: false\n" +
		"enable_metrics: false\n" +
		"refresh_on_startup: false\n"
	p := writeConfig(t, yaml)
	cfg, err := Load(p)
	require.NoError(t, err)
	assert.False(t, cfg.AutoBlacklist, "explicit auto_blacklist:false must survive")
	assert.False(t, cfg.EnableMetrics, "explicit enable_metrics:false must survive")
	assert.False(t, cfg.RefreshOnStartup, "explicit refresh_on_startup:false must survive")
}

// TestValidateV2 covers the v2 validation rules.
func TestValidateV2(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"bad strategy", "strategy: not-a-strategy\n"},
		{"bad http port", "entry:\n  http_port: 99999\n"},
		{"bad socks port", "entry:\n  socks_port: -1\n"},
		{"bad log level", "log_level: notalevel\n"},
		{"bad geoip db", "geoip_database: notadb\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeConfig(t, tc.yaml)
			_, err := Load(p)
			assert.Error(t, err)
		})
	}
}

// TestToSettings verifies the Config -> Settings conversion maps every field.
func TestToSettings(t *testing.T) {
	cfg := &Config{
		SystemName: "X", LogLevel: "warn", EnableMetrics: true,
		Entry:    EntryConfig{HTTPPort: 8080, SOCKSPort: 1080, BindAddress: "0.0.0.0", AllowLan: true, EnableMultiPort: true, PortRangeStart: 30000, PortRangeEnd: 30100},
		Strategy: "least-latency", MaxRetries: 2, RetryDelayMs: 100, UnhealthyThreshold: 5, AutoBlacklist: true, AutoRefresh: true, RefreshIntervalH: 12, RefreshOnStartup: true, EnableGeoIP: true, GeoIPDatabase: "ipinfo", PreferredRegions: "Europe",
		Checker:   CheckerConfig{TimeoutS: 7},
		Scheduler: SchedulerConfig{CheckIntervalS: 120},
		Auth:      AuthConfig{Password: "pw"},
	}
	s := ToSettings(cfg)
	assert.Equal(t, "X", s.SystemName)
	assert.Equal(t, 8080, s.HTTPPort)
	assert.Equal(t, 1080, s.SOCKSPort)
	assert.Equal(t, "least-latency", s.Strategy)
	assert.Equal(t, 5, s.UnhealthyThreshold)
	assert.Equal(t, 12, s.RefreshInterval)
	assert.Equal(t, 120, s.HealthCheckInterval)
	assert.Equal(t, 7, s.HealthCheckTimeout)
	assert.Equal(t, "ipinfo", s.GeoIPDatabase)
	assert.True(t, s.HasPassword)
}

// TestApplySettings verifies the Settings -> Config merge + reload detection.
func TestApplySettings(t *testing.T) {
	cfg := &Config{}
	reload := ApplySettings(cfg, Settings{
		SystemName: "X", HTTPPort: 8080, Strategy: "weighted", HealthCheckInterval: 60,
		UnhealthyThreshold: 7, RefreshInterval: 12, LogLevel: "debug",
	})
	assert.True(t, reload)
	assert.Equal(t, 8080, cfg.Entry.HTTPPort)
	assert.Equal(t, "weighted", cfg.Strategy)
	assert.Equal(t, 60, cfg.Scheduler.CheckIntervalS)
	assert.Equal(t, 7, cfg.UnhealthyThreshold)
	assert.Equal(t, 12, cfg.RefreshIntervalH)
	assert.Equal(t, "debug", cfg.LogLevel)
}

// TestApplySettingsNoReload verifies reload=false when nothing live changes.
func TestApplySettingsNoReload(t *testing.T) {
	cfg := &Config{}
	reload := ApplySettings(cfg, Settings{SystemName: "X", LogLevel: "info"})
	assert.False(t, reload)
	assert.Equal(t, "X", cfg.SystemName)
}

// TestApplySettingsModeTriggersReload verifies a run-mode change forces a
// reload even when ports are unchanged (proxy <-> distributor switches the
// entry listener on/off).
func TestApplySettingsModeTriggersReload(t *testing.T) {
	cfg := &Config{Mode: "proxy"}
	reload := ApplySettings(cfg, Settings{Mode: "distributor", SystemName: "X"})
	assert.True(t, reload)
	assert.Equal(t, "distributor", cfg.Mode)
}

// TestApplySettingsPreservesEntryKeysAndRules verifies a PUT /api/config body
// that OMITS entryAPIKeys/entryRules (the normal case — the UI edits keys +
// rules on a separate page) does NOT erase the live per-client keys / rules.
// This is the regression guard for the silent-erase bug where ApplySettings
// unconditionally overwrote c.Entry.APIKeys/Rules with the (empty) wire slice.
func TestApplySettingsPreservesEntryKeysAndRules(t *testing.T) {
	cfg := &Config{}
	cfg.Entry.APIKeys = []APIKeyConfig{{Name: "client-a", Key: "secret-a"}}
	cfg.Entry.Rules = []RuleConfig{{Match: "*.cn", Action: "direct"}}
	// Settings body edits only system-name — keys/rules fields left zero.
	ApplySettings(cfg, Settings{SystemName: "X"})
	assert.Len(t, cfg.Entry.APIKeys, 1, "per-client keys preserved when PUT body omits entryAPIKeys")
	assert.Equal(t, "client-a", cfg.Entry.APIKeys[0].Name)
	assert.Len(t, cfg.Entry.Rules, 1, "routing rules preserved when PUT body omits entryRules")
	assert.Equal(t, "*.cn", cfg.Entry.Rules[0].Match)
}

// TestSettingsJSONRoundtrip verifies the JSON encode/decode round-trips.
func TestSettingsJSONRoundtrip(t *testing.T) {
	s := Settings{SystemName: "X", HTTPPort: 8080, HasPassword: true}
	b, err := SettingsJSON(s)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"hasPassword": true`)
	got, err := ParseSettingsJSON(b)
	require.NoError(t, err)
	assert.Equal(t, s.SystemName, got.SystemName)
	assert.True(t, got.HasPassword)
}

// TestPersist verifies the config is written to disk as YAML.
func TestPersist(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfg := &Config{SystemName: "X", Strategy: "weighted", API: APIConfig{Addr: ":8080"}, Store: StoreConfig{Path: "x.db"}}
	require.NoError(t, Persist(cfg, path))
	loaded, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, "X", loaded.SystemName)
	assert.Equal(t, "weighted", loaded.Strategy)
}

// TestSetPassword verifies the password setter.
func TestSetPassword(t *testing.T) {
	cfg := &Config{}
	SetPassword(cfg, "new")
	assert.Equal(t, "new", cfg.Auth.Password)
}

// --- C1/C2/C3 security defaults --------------------------------------------

// TestApplyDefaultsSeedsCORSOrigins verifies the CORS allowlist gets safe
// local-only defaults when empty, so a freshly deployed instance does not
// silently ship credentialed cross-origin access.
func TestApplyDefaultsSeedsCORSOrigins(t *testing.T) {
	cfg := &Config{}
	cfg.ApplyDefaults()
	require.NotEmpty(t, cfg.API.CORSOrigins)
	assert.Contains(t, cfg.API.CORSOrigins, "http://127.0.0.1:8090")
	assert.Contains(t, cfg.API.CORSOrigins, "http://localhost:8090")
}

// TestApplyDefaultsPreservesExplicitCORSOrigins verifies a config that
// explicitly sets CORS origins is not overwritten by the defaults.
func TestApplyDefaultsPreservesExplicitCORSOrigins(t *testing.T) {
	cfg := &Config{}
	cfg.API.CORSOrigins = []string{"https://panel.example.com"}
	cfg.ApplyDefaults()
	require.Len(t, cfg.API.CORSOrigins, 1)
	assert.Equal(t, "https://panel.example.com", cfg.API.CORSOrigins[0])
}

// TestWarnInsecureDefaultsEmittedOnDefaultPassword verifies the config loader
// emits a prominent warning when the password is still the well-known default
// "admin". We capture the log output via a bytes.Buffer to assert the message.
func TestWarnInsecureDefaultsEmittedOnDefaultPassword(t *testing.T) {
	// Capture log output.
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)

	// Build a config with the default password and trigger the warning.
	cfg := &Config{}
	cfg.ApplyDefaults()
	assert.Equal(t, DefaultPassword, cfg.Auth.Password)
	cfg.warnInsecureDefaults()

	out := buf.String()
	assert.Contains(t, out, "USING DEFAULT PASSWORD", "must warn on default password")
	assert.Contains(t, out, "admin", "warning must name the default value")
}

// TestWarnInsecureDefaultsShortPassword verifies the loader warns about a
// non-blank but short password (< 4 chars), without rejecting it.
func TestWarnInsecureDefaultsShortPassword(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)

	cfg := &Config{}
	cfg.ApplyDefaults()
	cfg.Auth.Password = "ab" // short but not default
	cfg.warnInsecureDefaults()
	assert.Contains(t, buf.String(), "shorter than 4")
}

// TestValidateDoesNotRejectDefaultPassword verifies Validate does NOT hard
// reject the documented "admin" default — first-run bootstrap depends on it.
func TestValidateDoesNotRejectDefaultPassword(t *testing.T) {
	cfg := &Config{}
	cfg.ApplyDefaults()
	// ApplyDefaults sets password to "admin"; Validate must not error.
	assert.NoError(t, cfg.Validate())
}

// TestStoreBackendDefaults verifies the SQL backend defaults: sqlite gets a
// local-file DSN default when none is provided, and a fully-specified postgres
// config validates. The bbolt default (empty driver → data/astroxy.db) is
// already covered by TestLoadDefaults.
func TestStoreBackendDefaults(t *testing.T) {
	t.Run("sqlite default dsn", func(t *testing.T) {
		p := writeConfig(t, "store:\n  driver: sqlite\n")
		cfg, err := Load(p)
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, "sqlite", cfg.Store.Driver)
		assert.Equal(t, "data/astroxy.db", cfg.Store.DSN, "sqlite should default DSN to a local file")
		assert.Empty(t, cfg.Store.Path, "path is unused for SQL backends")
		require.NoError(t, cfg.Validate(), "sqlite with default DSN must validate")
	})

	t.Run("postgres with dsn", func(t *testing.T) {
		p := writeConfig(t, "store:\n  driver: postgres\n  dsn: \"postgres://u:p@h:5432/db\"\n")
		cfg, err := Load(p)
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, "postgres", cfg.Store.Driver)
		assert.Equal(t, "postgres://u:p@h:5432/db", cfg.Store.DSN)
		require.NoError(t, cfg.Validate(), "postgres with explicit DSN must validate")
	})
}

// TestStoreBackendValidateErrors verifies the SQL backend validation rules:
// mysql/postgres require a DSN, and an unrecognized driver is rejected. Load
// calls ApplyDefaults then Validate, so these surface as Load errors.
func TestStoreBackendValidateErrors(t *testing.T) {
	cases := []struct {
		name   string
		yaml   string
		errSub string
	}{
		{
			name:   "mysql missing dsn",
			yaml:   "store:\n  driver: mysql\n",
			errSub: `store.dsn must be set for driver "mysql"`,
		},
		{
			name:   "postgres missing dsn",
			yaml:   "store:\n  driver: postgres\n",
			errSub: `store.dsn must be set for driver "postgres"`,
		},
		{
			name:   "unsupported driver",
			yaml:   "store:\n  driver: cassandra\n",
			errSub: `store.driver "cassandra" is not supported`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeConfig(t, tc.yaml)
			_, err := Load(p)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.errSub)
		})
	}
}

// TestStoreMySQLDSNParseTime verifies ApplyDefaults injects parseTime=true into
// a mysql DSN that lacks it (without it the go-sql-driver returns DATETIME as
// []byte and the expires_at column round-trip breaks), while leaving a DSN that
// already carries parseTime untouched. Other drivers (sqlite/postgres) are not
// modified.
func TestStoreMySQLDSNParseTime(t *testing.T) {
	t.Run("injects parseTime when missing", func(t *testing.T) {
		cfg := &Config{}
		cfg.Store.Driver = "mysql"
		cfg.Store.DSN = "user:pass@tcp(host:3306)/db"
		cfg.ApplyDefaults()
		assert.Contains(t, cfg.Store.DSN, "parseTime=true",
			"mysql DSN without parseTime must gain it after ApplyDefaults")
		assert.True(t, dsnHasParseTime(cfg.Store.DSN),
			"dsnHasParseTime must detect the injected param")
	})

	t.Run("preserves existing query params and parseTime", func(t *testing.T) {
		cfg := &Config{}
		cfg.Store.Driver = "mysql"
		cfg.Store.DSN = "user:pass@tcp(host:3306)/db?loc=Local&parseTime=true"
		orig := cfg.Store.DSN
		cfg.ApplyDefaults()
		assert.Equal(t, orig, cfg.Store.DSN,
			"DSN already carrying parseTime must not be modified or duplicated")
	})

	t.Run("appends parseTime alongside existing params", func(t *testing.T) {
		cfg := &Config{}
		cfg.Store.Driver = "mysql"
		cfg.Store.DSN = "user:pass@tcp(host:3306)/db?loc=Local"
		cfg.ApplyDefaults()
		assert.Contains(t, cfg.Store.DSN, "loc=Local",
			"existing query params must be preserved")
		assert.Contains(t, cfg.Store.DSN, "parseTime=true",
			"parseTime must be appended with & when other params exist")
		assert.Equal(t, 1, strings.Count(cfg.Store.DSN, "parseTime"),
			"parseTime must appear exactly once")
	})

	t.Run("sqlite and postgres DSNs are untouched", func(t *testing.T) {
		cfg := &Config{}
		cfg.Store.Driver = "sqlite"
		cfg.Store.DSN = "data/astroxy.db"
		cfg.ApplyDefaults()
		assert.Equal(t, "data/astroxy.db", cfg.Store.DSN,
			"sqlite DSN must not receive mysql params")

		cfg = &Config{}
		cfg.Store.Driver = "postgres"
		cfg.Store.DSN = "postgres://u:p@h:5432/db?sslmode=disable"
		cfg.ApplyDefaults()
		assert.Equal(t, "postgres://u:p@h:5432/db?sslmode=disable", cfg.Store.DSN,
			"postgres DSN must not receive mysql params")
	})

	t.Run("empty mysql DSN is left for Validate to reject", func(t *testing.T) {
		cfg := &Config{}
		cfg.Store.Driver = "mysql"
		cfg.ApplyDefaults()
		assert.Empty(t, cfg.Store.DSN,
			"empty mysql DSN must not gain a lone parseTime; Validate rejects it")
	})
}

