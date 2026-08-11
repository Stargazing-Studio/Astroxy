// Package config loads and validates the proxy pool configuration from a YAML
// file. Unknown fields are ignored (so configs can be forward-compatible) and
// missing fields fall back to sensible defaults applied during Validate.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the top-level configuration object.
type Config struct {
	Sources   []SourceConfig  `yaml:"sources"`
	Checker   CheckerConfig   `yaml:"checker"`
	Scheduler SchedulerConfig `yaml:"scheduler"`
	Store     StoreConfig     `yaml:"store"`
	API       APIConfig       `yaml:"api"`
	Geo       GeoConfig       `yaml:"geo"`
	UserAgent string          `yaml:"user_agent"`

	// --- v2 API contract fields (API_CONTRACT.md §8) ---------------------

	Auth               AuthConfig  `yaml:"auth"`
	Entry              EntryConfig `yaml:"entry"`
	Strategy           string      `yaml:"strategy"`
	MaxRetries         int         `yaml:"max_retries"`
	RetryDelayMs       int         `yaml:"retry_delay_ms"`
	UnhealthyThreshold int         `yaml:"unhealthy_threshold"`
	AutoBlacklist      bool        `yaml:"auto_blacklist"`
	AutoRefresh        bool        `yaml:"auto_refresh"`
	RefreshIntervalH   int         `yaml:"refresh_interval_h"`
	RefreshOnStartup   bool        `yaml:"refresh_on_startup"`
	EnableGeoIP        bool        `yaml:"enable_geoip"`
	GeoIPDatabase      string      `yaml:"geoip_database"`
	PreferredRegions   string      `yaml:"preferred_regions"`
	SystemName         string      `yaml:"system_name"`
	LogLevel           string      `yaml:"log_level"`
	EnableMetrics      bool        `yaml:"enable_metrics"`
}

// AuthConfig holds the session password.
type AuthConfig struct {
	Password string `yaml:"password"`
}

// EntryConfig configures the entry listeners (HTTP CONNECT + SOCKS5).
type EntryConfig struct {
	HTTPPort        int    `yaml:"http_port"`
	SOCKSPort       int    `yaml:"socks_port"`
	BindAddress     string `yaml:"bind_address"`
	AllowLan        bool   `yaml:"allow_lan"`
	EnableMultiPort bool   `yaml:"enable_multi_port"`
	PortRangeStart  int    `yaml:"port_range_start"`
	PortRangeEnd    int    `yaml:"port_range_end"`
}

// SourceConfig describes a single fetch source. The Type selects which source
// adapter handles it; URL is the address for HTTP-backed sources.
type SourceConfig struct {
	Name     string `yaml:"name"`
	Type     string `yaml:"type"` // listparser | clashyaml | v2base64 | geonode
	URL      string `yaml:"url"`
	Enabled  bool   `yaml:"enabled"`
	Scheme   string `yaml:"scheme"` // default scheme for type-less listparser entries
	TimeoutS int    `yaml:"timeout_s"`
}

// CheckerConfig controls the verification worker pool.
type CheckerConfig struct {
	Concurrency        int      `yaml:"concurrency"`
	TimeoutS           int      `yaml:"timeout_s"`
	SpeedtestURL       string   `yaml:"speedtest_url"`
	SpeedtestFallbacks []string `yaml:"speedtest_fallbacks"` // extra probe targets tried in order when the primary fails
	DownloadBytes      int      `yaml:"download_bytes"`
	// EgressEchoURLs are HTTP endpoints that echo the caller's IP (Cloudflare
	// cdn-cgi/trace, ipify, …). After a node is confirmed alive, a small GET to
	// each is tunnelled through the proxy to capture its EXIT IP — the IP the
	// wider internet sees — which the offline GeoIP DB then maps to a country.
	// Empty disables egress capture (country falls back to the node host IP).
	EgressEchoURLs []string `yaml:"egress_echo_urls"`
}

// SchedulerConfig holds the periodic fetch / check intervals.
type SchedulerConfig struct {
	FetchIntervalS int `yaml:"fetch_interval_s"`
	CheckIntervalS int `yaml:"check_interval_s"`
}

// StoreConfig points at the on-disk bbolt database file.
type StoreConfig struct {
	Path string `yaml:"path"`
}

// APIConfig configures the HTTP server.
type APIConfig struct {
	Addr string `yaml:"addr"`
}

// GeoConfig configures GeoIP resolution. MMDBPath is optional; when absent the
// online fallback resolver is used.
//
// MMDBSources enables offline multi-source GeoIP: a list of MMDB download URLs
// fetched and refreshed on MMDBRefreshInterval (default 24h). All downloaded
// databases are queried as a federation — the first source returning a valid
// 2-letter ISO country code wins — so a single source's blind spots are
// covered by the others. When set, this takes priority over MMDBPath and the
// online resolver.
type GeoConfig struct {
	MMDBPath            string   `yaml:"mmdb_path"`
	MMDBDir             string   `yaml:"mmdb_dir"`              // directory for downloaded MMDBs (default "data/geo")
	MMDBSources         []string `yaml:"mmdb_sources"`          // URLs of MMDB files to download + federate
	MMDBRefreshInterval string   `yaml:"mmdb_refresh_interval"` // e.g. "24h"; default 24h
	OnlineURL           string   `yaml:"online_url"`            // template, %s replaced by IP
	TimeoutS            int      `yaml:"timeout_s"`
}

// Load reads and parses the YAML file at path, then applies defaults and
// validates the result. It returns an error if the file cannot be read, parsed
// or fails validation.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// applyDefaults fills in zero values with sensible defaults. It mutates the
// config in place.
func (c *Config) applyDefaults() {
	c.ApplyDefaults()
}

// ApplyDefaults fills in zero values with sensible defaults and is the exported
// form of applyDefaults, so the API layer (and other external callers) can
// normalize a config received over the wire before validating it.
func (c *Config) ApplyDefaults() {
	if c.UserAgent == "" {
		c.UserAgent = "Astroxy/1.0"
	}
	if c.Checker.Concurrency == 0 {
		c.Checker.Concurrency = 50
	}
	if c.Checker.TimeoutS <= 0 {
		c.Checker.TimeoutS = 8
	}
	if c.Checker.SpeedtestURL == "" {
		// A lightweight 204 reachability endpoint (Google's), used to confirm a
		// proxy can tunnel an HTTP request. Reliable globally and returns no
		// body, so every passing proxy is recorded alive regardless of speedtest
		// download size. Swap for an echo URL (httpbin/...) in config to also
		// measure download speed.
		c.Checker.SpeedtestURL = "http://www.gstatic.com/generate_204"
	}
	if len(c.Checker.SpeedtestFallbacks) == 0 {
		// A proxy is alive if it reaches ANY probe target. These fallbacks catch
		// exits that can reach Cloudflare/Baidu capture-portal endpoints but not
		// gstatic (measured at ~11% of otherwise-"dead" free proxies).
		c.Checker.SpeedtestFallbacks = []string{
			"http://cp.cloudflare.com/generate_204",
			"http://www.baidu.com/",
			"http://1.1.1.1/cdn-cgi/trace",
			"http://detectportal.firefox.com/canonical.html",
		}
	}
	if len(c.Checker.EgressEchoURLs) == 0 {
		// Endpoints that echo the caller's IP, used to capture each alive node's
		// EXIT IP (the IP the wider internet sees, which may differ from the node's
		// own host IP for relaying proxies). Tried in order; the first that yields a
		// parseable IP wins. All are plain HTTP so they work through http/socks
		// proxies and the in-package ss/vmess/trojan/vless handshakes.
		c.Checker.EgressEchoURLs = []string{
			"http://1.1.1.1/cdn-cgi/trace",  // body "ip=<addr>" (Cloudflare)
			"http://checkip.amazonaws.com/", // bare IP
			"http://api.ipify.org/",         // bare IP
		}
	}
	if c.Checker.DownloadBytes <= 0 {
		// 256KiB: enough to confirm a proxy can relay bytes and gauge a rough
		// speed. 1MiB kept slow-but-alive nodes holding an ephemeral port for the
		// full request timeout, which under high concurrency exhausted the OS port
		// pool and made the back half of a run fail instantly.
		c.Checker.DownloadBytes = 256 << 10 // 256 KiB
	}
	if c.Scheduler.FetchIntervalS <= 0 {
		c.Scheduler.FetchIntervalS = 600
	}
	if c.Scheduler.CheckIntervalS <= 0 {
		c.Scheduler.CheckIntervalS = 300
	}
	if c.Store.Path == "" {
		c.Store.Path = "data/astroxy.db"
	}
	if c.API.Addr == "" {
		c.API.Addr = "127.0.0.1:8080"
	}
	if c.Geo.OnlineURL == "" {
		c.Geo.OnlineURL = "http://ip-api.com/json/%s"
	}
	if c.Geo.TimeoutS <= 0 {
		c.Geo.TimeoutS = 5
	}
	if c.Geo.MMDBDir == "" {
		c.Geo.MMDBDir = "data/geo"
	}
	if c.Geo.MMDBRefreshInterval == "" {
		c.Geo.MMDBRefreshInterval = "24h"
	}
	for i := range c.Sources {
		if c.Sources[i].TimeoutS <= 0 {
			c.Sources[i].TimeoutS = 30
		}
	}

	// --- v2 defaults ------------------------------------------------------
	if c.Auth.Password == "" {
		c.Auth.Password = "admin"
	}
	if c.Strategy == "" {
		c.Strategy = "round-robin"
	}
	if c.MaxRetries <= 0 {
		c.MaxRetries = 1
	}
	if c.RetryDelayMs <= 0 {
		c.RetryDelayMs = 200
	}
	if c.UnhealthyThreshold <= 0 {
		c.UnhealthyThreshold = 3
	}
	// AutoBlacklist defaults to true; only flips when explicitly set false.
	if !c.AutoBlacklist {
		c.AutoBlacklist = true
	}
	if c.RefreshIntervalH <= 0 {
		c.RefreshIntervalH = 6
	}
	if c.SystemName == "" {
		c.SystemName = "Astroxy"
	}
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	if c.GeoIPDatabase == "" {
		c.GeoIPDatabase = "maxmind"
	}
	if c.Entry.BindAddress == "" {
		c.Entry.BindAddress = "0.0.0.0"
	}
	// EnableMetrics defaults to true; EnableGeoIP/AutoRefresh/RefreshOnStartup
	// default to false (zero value) unless set.
	if !c.EnableMetrics {
		c.EnableMetrics = true
	}
}

// Validate checks the config for internal consistency. It is called after
// applyDefaults, so it can rely on the defaults being present.
func (c *Config) Validate() error {
	if c.Checker.Concurrency <= 0 {
		return fmt.Errorf("checker.concurrency must be > 0")
	}
	if c.Checker.TimeoutS <= 0 {
		return fmt.Errorf("checker.timeout_s must be > 0")
	}
	if c.Checker.SpeedtestURL == "" {
		return fmt.Errorf("checker.speedtest_url must be set")
	}
	if c.Scheduler.FetchIntervalS <= 0 {
		return fmt.Errorf("scheduler.fetch_interval_s must be > 0")
	}
	if c.Scheduler.CheckIntervalS <= 0 {
		return fmt.Errorf("scheduler.check_interval_s must be > 0")
	}
	if c.Store.Path == "" {
		return fmt.Errorf("store.path must be set")
	}
	if c.API.Addr == "" {
		return fmt.Errorf("api.addr must be set")
	}
	for i, s := range c.Sources {
		if !s.Enabled {
			continue
		}
		if s.Name == "" {
			return fmt.Errorf("sources[%d].name is required", i)
		}
		if s.Type == "" {
			return fmt.Errorf("sources[%d].type is required", i)
		}
		if needsURL(s.Type) && s.URL == "" {
			return fmt.Errorf("sources[%d].url is required for type %q", i, s.Type)
		}
	}
	// v2 validation.
	switch c.Strategy {
	case "", "round-robin", "random", "least-latency", "least-connections", "weighted":
	default:
		return fmt.Errorf("strategy %q is not supported", c.Strategy)
	}
	if c.Entry.HTTPPort < 0 || c.Entry.HTTPPort > 65535 {
		return fmt.Errorf("entry.http_port out of range")
	}
	if c.Entry.SOCKSPort < 0 || c.Entry.SOCKSPort > 65535 {
		return fmt.Errorf("entry.socks_port out of range")
	}
	if c.Entry.EnableMultiPort {
		if c.Entry.PortRangeStart > c.Entry.PortRangeEnd {
			return fmt.Errorf("entry.port_range_start > port_range_end")
		}
	}
	switch c.LogLevel {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log_level %q is not supported", c.LogLevel)
	}
	switch c.GeoIPDatabase {
	case "", "maxmind", "ipinfo", "ip2location":
	default:
		return fmt.Errorf("geoip_database %q is not supported", c.GeoIPDatabase)
	}
	return nil
}

// needsURL reports whether a source type requires a URL.
func needsURL(t string) bool {
	switch t {
	case "listparser", "clashyaml", "v2base64", "geonode":
		return true
	}
	return false
}

// FetchInterval returns the configured fetch interval as a duration.
func (c *Config) FetchInterval() time.Duration {
	return time.Duration(c.Scheduler.FetchIntervalS) * time.Second
}

// CheckInterval returns the configured check interval as a duration.
func (c *Config) CheckInterval() time.Duration {
	return time.Duration(c.Scheduler.CheckIntervalS) * time.Second
}
