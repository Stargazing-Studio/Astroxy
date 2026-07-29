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
	Concurrency   int    `yaml:"concurrency"`
	TimeoutS      int    `yaml:"timeout_s"`
	SpeedtestURL  string `yaml:"speedtest_url"`
	DownloadBytes int    `yaml:"download_bytes"`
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
type GeoConfig struct {
	MMDBPath  string `yaml:"mmdb_path"`
	OnlineURL string `yaml:"online_url"` // template, %s replaced by IP
	TimeoutS  int    `yaml:"timeout_s"`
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
		c.UserAgent = "ProxyPool/1.0"
	}
	if c.Checker.Concurrency == 0 {
		c.Checker.Concurrency = 50
	}
	if c.Checker.TimeoutS <= 0 {
		c.Checker.TimeoutS = 10
	}
	if c.Checker.SpeedtestURL == "" {
		c.Checker.SpeedtestURL = "http://httpbin.org/get"
	}
	if c.Checker.DownloadBytes <= 0 {
		c.Checker.DownloadBytes = 1024 * 1024 // 1 MiB
	}
	if c.Scheduler.FetchIntervalS <= 0 {
		c.Scheduler.FetchIntervalS = 600
	}
	if c.Scheduler.CheckIntervalS <= 0 {
		c.Scheduler.CheckIntervalS = 300
	}
	if c.Store.Path == "" {
		c.Store.Path = "data/proxypool.db"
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
	for i := range c.Sources {
		if c.Sources[i].TimeoutS <= 0 {
			c.Sources[i].TimeoutS = 30
		}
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
