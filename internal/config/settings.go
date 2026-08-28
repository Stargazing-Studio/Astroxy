package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Settings is the wire JSON object saved by the settings page (API_CONTRACT.md
// §8). Field names are camelCase and match the contract exactly. It is the
// view the GET/PUT /api/config handlers marshal; conversion to/from the
// internal Config is via ToSettings / ApplySettings.
//
// Note the field-name discrepancies vs the internal Config that the conversion
// reconciles:
//   - retryDelay is in ms (Config.RetryDelayMs) — identity mapping.
//   - healthCheckInterval/healthCheckTimeout map to Checker/health-check
//     timing; we keep them in seconds here matching the contract.
//   - refreshInterval is in hours (Config.RefreshIntervalH).
type Settings struct {
	SystemName          string `json:"systemName"`
	LogLevel            string `json:"logLevel"`
	EnableMetrics       bool   `json:"enableMetrics"`
	Mode                string `json:"mode"`
	HTTPPort            int    `json:"httpPort"`
	SOCKSPort           int    `json:"socksPort"`
	BindAddress         string `json:"bindAddress"`
	AllowLan            bool   `json:"allowLan"`
	EnableMultiPort     bool   `json:"enableMultiPort"`
	PortRangeStart      int    `json:"portRangeStart"`
	PortRangeEnd        int    `json:"portRangeEnd"`
	Strategy            string `json:"strategy"`
	MaxRetries          int    `json:"maxRetries"`
	RetryDelay          int    `json:"retryDelay"`
	HealthCheckInterval int    `json:"healthCheckInterval"`
	HealthCheckTimeout  int    `json:"healthCheckTimeout"`
	UnhealthyThreshold  int    `json:"unhealthyThreshold"`
	AutoBlacklist       bool   `json:"autoBlacklist"`
	AutoRefresh         bool   `json:"autoRefresh"`
	RefreshInterval     int    `json:"refreshInterval"`
	RefreshOnStartup    bool   `json:"refreshOnStartup"`
	EnableGeoIP         bool   `json:"enableGeoIP"`
	GeoIPDatabase       string `json:"geoIPDatabase"`
	PreferredRegions    string `json:"preferredRegions"`

	// NodeTTL is the per-node time-to-live in seconds surfaced on the settings
	// page. 0 disables age-based expiry. ApplySettings only overwrites the
	// config when the field is > 0, so a UI save that omits it cannot wipe an
	// operator's YAML-set TTL.
	NodeTTL int `json:"nodeTTL,omitempty"`

	// ReaperInterval is how often the reaper scans for expired nodes, in
	// seconds. It round-trips the same way as NodeTTL: ApplySettings only
	// overwrites the config when the field is > 0, so a UI save that omits it
	// keeps the operator's YAML-set interval.
	ReaperInterval int `json:"reaperInterval,omitempty"`

	// HasPassword is set on GET responses to indicate an auth password is
	// configured (the password itself is never returned).
	HasPassword bool `json:"hasPassword,omitempty"`

	// PasswordIsDefault is set on GET responses when the configured password is
	// still the well-known default ("admin"). The UI shows a prominent warning
	// banner so first-run operators change it before exposing the API. It is
	// never set when HasPassword is false.
	PasswordIsDefault bool `json:"passwordIsDefault,omitempty"`

	// EntryAPIKeys is the per-client entry authentication key list. The keys are
	// surfaced to the settings page so an operator can review/rotate them. The
	// Key field is included (these are operational secrets, not the admin login
	// password) — the UI is expected to mask it.
	EntryAPIKeys []APIKeyConfig `json:"entryAPIKeys,omitempty"`

	// EntryRules is the domain-routing rule list. Surfaced so the UI can edit
	// routing rules alongside the rest of the entry config.
	EntryRules []RuleConfig `json:"entryRules,omitempty"`
}

// ToSettings converts an internal Config into the wire Settings DTO. It maps
// health check timing from the Checker section (timeout_s) and the scheduler
// check interval. hasPassword is set when a non-empty password is configured.
func ToSettings(c *Config) Settings {
	s := Settings{
		SystemName:         c.SystemName,
		LogLevel:           c.LogLevel,
		EnableMetrics:      c.EnableMetrics,
		Mode:               c.Mode,
		HTTPPort:           c.Entry.HTTPPort,
		SOCKSPort:          c.Entry.SOCKSPort,
		BindAddress:        c.Entry.BindAddress,
		AllowLan:           c.Entry.AllowLan,
		EnableMultiPort:    c.Entry.EnableMultiPort,
		PortRangeStart:     c.Entry.PortRangeStart,
		PortRangeEnd:       c.Entry.PortRangeEnd,
		Strategy:           c.Strategy,
		MaxRetries:         c.MaxRetries,
		RetryDelay:         c.RetryDelayMs,
		HealthCheckTimeout: c.Checker.TimeoutS,
		UnhealthyThreshold: c.UnhealthyThreshold,
		AutoBlacklist:      c.AutoBlacklist,
		AutoRefresh:        c.AutoRefresh,
		RefreshInterval:    c.RefreshIntervalH,
		RefreshOnStartup:   c.RefreshOnStartup,
		EnableGeoIP:        c.EnableGeoIP,
		GeoIPDatabase:      c.GeoIPDatabase,
		PreferredRegions:   c.PreferredRegions,
		HasPassword:        c.Auth.Password != "",
		// PasswordIsDefault flags that the configured password is still the
		// well-known bootstrap default so the UI can show a "change it before
		// exposing the API" banner. We compare against this package's
		// DefaultPassword constant (which mirrors auth.DefaultPassword) rather
		// than importing auth — the config package must not depend on auth
		// (that would be an import cycle). Only set when a password is present.
		PasswordIsDefault: c.Auth.Password != "" && c.Auth.Password == DefaultPassword,
		EntryAPIKeys:       append([]APIKeyConfig(nil), c.Entry.APIKeys...),
		EntryRules:         append([]RuleConfig(nil), c.Entry.Rules...),
	}
	// Health check interval comes from the scheduler check interval (seconds).
	s.HealthCheckInterval = c.Scheduler.CheckIntervalS
	// Node TTL is surfaced so the UI can show/change it. 0 means disabled.
	s.NodeTTL = c.Scheduler.NodeTTLS
	// Reaper interval is surfaced alongside NodeTTL so the UI can tune how
	// often expired nodes are swept.
	s.ReaperInterval = c.Scheduler.ReaperIntervalS
	return s
}

// ApplySettings merges a wire Settings DTO into an internal Config, applying
// the values that map to v2 fields. It does NOT touch the password (the wire
// form never carries it); callers update the password via a separate path. The
// returned bool indicates whether the change requires a listener/scheduler
// restart (port/strategy/health-check changes).
func ApplySettings(c *Config, s Settings) bool {
	c.SystemName = s.SystemName
	c.LogLevel = s.LogLevel
	c.EnableMetrics = s.EnableMetrics
	c.Mode = s.Mode
	c.Entry.HTTPPort = s.HTTPPort
	c.Entry.SOCKSPort = s.SOCKSPort
	c.Entry.BindAddress = s.BindAddress
	c.Entry.AllowLan = s.AllowLan
	c.Entry.EnableMultiPort = s.EnableMultiPort
	c.Entry.PortRangeStart = s.PortRangeStart
	c.Entry.PortRangeEnd = s.PortRangeEnd
	c.Strategy = s.Strategy
	c.MaxRetries = s.MaxRetries
	c.RetryDelayMs = s.RetryDelay
	c.Checker.TimeoutS = s.HealthCheckTimeout
	c.UnhealthyThreshold = s.UnhealthyThreshold
	c.AutoBlacklist = s.AutoBlacklist
	c.AutoRefresh = s.AutoRefresh
	c.RefreshIntervalH = s.RefreshInterval
	c.RefreshOnStartup = s.RefreshOnStartup
	c.EnableGeoIP = s.EnableGeoIP
	c.GeoIPDatabase = s.GeoIPDatabase
	c.PreferredRegions = s.PreferredRegions
	if s.HealthCheckInterval > 0 {
		c.Scheduler.CheckIntervalS = s.HealthCheckInterval
	}
	// Node TTL: only overwrite when the field is explicitly set (> 0). A UI
	// save that omits nodeTTL leaves the YAML/operator-set value intact; an
	// explicit 0 here would disable age-based expiry, but we cannot distinguish
	// "omitted" from "explicit 0" over the JSON wire (both deserialize to 0),
	// so we treat 0 as "do not touch" and require a config.yaml edit to disable.
	// This matches the HealthCheckInterval handling above.
	if s.NodeTTL > 0 {
		c.Scheduler.NodeTTLS = s.NodeTTL
	}
	// Reaper interval: same "> 0 to overwrite" semantics as NodeTTL so an
	// omitted field on a partial save cannot zero out the reaper cadence.
	if s.ReaperInterval > 0 {
		c.Scheduler.ReaperIntervalS = s.ReaperInterval
	}

	// Per-client entry API keys + routing rules are managed via the dedicated
	// /api/entry/keys + /api/config endpoints (API_CONTRACT.md §8a/§8b) and MUST
	// NOT be touched here: the Settings page reads them (ToSettings surfaces
	// EntryAPIKeys/EntryRules) so the UI can display them, but a PUT /api/config
	// body that omits them — which is the normal case, since the UI edits keys
	// and rules on a separate page — would silently erase the live key set /
	// rule set if we copied them over verbatim. Leaving c.Entry.APIKeys + Rules
	// untouched keeps "settings page is the source of truth" true only for the
	// fields the page actually owns.

	// A reload is required only when the run mode or the listener ports change:
	// those are the only fields that cannot be hot-swapped. Strategy is now
	// hot-swapped by entry.UpdateConfig (the selector is rebuilt), and the
	// scheduler check/fetch/reaper intervals + NodeTTL are hot-swapped by
	// scheduler.UpdateConfig, so neither forces a listener restart. Mode
	// changes switch between proxy (full entry listener) and distributor (no
	// listener), so they force a reload. Rule changes are applied live (the
	// rule engine reads the slice each connection) so they do NOT force a reload.
	requiresReload := s.Mode != "" || s.HTTPPort != 0 || s.SOCKSPort != 0
	return requiresReload
}

// SettingsJSON marshals Settings to pretty JSON for the API.
func SettingsJSON(s Settings) ([]byte, error) {
	return json.MarshalIndent(s, "", "  ")
}

// ParseSettingsJSON decodes a wire Settings JSON body.
func ParseSettingsJSON(b []byte) (Settings, error) {
	var s Settings
	err := json.Unmarshal(b, &s)
	if err != nil {
		return s, fmt.Errorf("parse settings: %w", err)
	}
	return s, nil
}

// Persist writes the config to path as YAML, creating parent dirs.
func Persist(c *Config, path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create config dir: %w", err)
		}
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

// SetPassword updates the configured auth password in place.
func SetPassword(c *Config, pw string) {
	c.Auth.Password = pw
}
