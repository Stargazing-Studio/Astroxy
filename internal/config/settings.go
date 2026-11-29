package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Stargazing-Studio/Astroxy/internal/alerts"
	"github.com/Stargazing-Studio/Astroxy/internal/clienttemplate"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/outboundengine"
	"gopkg.in/yaml.v3"
	"slices"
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
	Subscription           *SubscriptionConfig       `json:"subscription,omitempty"`
	Engine                 *outboundengine.Config    `json:"engine,omitempty"`
	Alerts                 *alerts.Config            `json:"alerts,omitempty"`
	Scenarios              []model.ScenarioTemplate  `json:"scenarios"`
	ConnectTimeoutSeconds  int                       `json:"connectTimeoutSeconds"`
	HedgeDelayMilliseconds int                       `json:"hedgeDelayMilliseconds"`
	ListenerProfiles       []ListenerProfile         `json:"listenerProfiles,omitempty"`
	SubscriptionTemplates  *clienttemplate.Templates `json:"subscriptionTemplates,omitempty"`
	CheckTargets           []model.ProbeTarget       `json:"checkTargets"`
	Outbound               *OutboundConfig           `json:"outbound,omitempty"`
	Cleanup                *CleanupConfig            `json:"cleanup,omitempty"`
	SystemName             string                    `json:"systemName"`
	LogLevel               string                    `json:"logLevel"`
	EnableMetrics          bool                      `json:"enableMetrics"`
	Mode                   string                    `json:"mode"`
	HTTPPort               int                       `json:"httpPort"`
	SOCKSPort              int                       `json:"socksPort"`
	BindAddress            string                    `json:"bindAddress"`
	AllowLan               bool                      `json:"allowLan"`
	// Inclusive mixed-protocol range; takes effect on restart.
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
	// Provider changes take effect after a service restart.
	EnableGeoIP   bool   `json:"enableGeoIP"`
	GeoIPDatabase string `json:"geoIPDatabase"`
	// Entry selection prefers this region and falls back when no candidate matches.
	PreferredRegions string `json:"preferredRegions"`

	// Only admins receive this credential; API patches may explicitly clear it.
	SubToken string `json:"subToken,omitempty"`

	// API patches distinguish zero (disable new expiry) from omission.
	NodeTTL int `json:"nodeTTL,omitempty"`

	// ReaperInterval is how often the reaper scans for expired nodes, in
	// seconds. It round-trips the same way as NodeTTL: ApplySettings only
	// overwrites the config when the field is > 0, so a UI save that omits it
	// keeps the operator's YAML-set interval.
	ReaperInterval int `json:"reaperInterval,omitempty"`

	// HasPassword is set on GET responses to indicate an auth password is
	// configured (the password itself is never returned).
	HasPassword    bool `json:"hasPassword,omitempty"`
	RequiresReload bool `json:"requiresReload"`

	// PasswordIsDefault is set on GET responses when the configured password is
	// still the well-known default ("admin"). The UI shows a prominent warning
	// banner so first-run operators change it before exposing the API. It is
	// never set when HasPassword is false.
	PasswordIsDefault bool `json:"passwordIsDefault,omitempty"`

	// EntryAPIKeys is the per-client entry authentication key list, surfaced so
	// the settings page can show which named keys exist. The Key field is
	// deliberately left empty here: key material is only returned by the
	// admin-only /api/entry/keys endpoint, so a viewer/operator who can read
	// GET /api/config cannot exfiltrate the entry credentials from it. Callers
	// that need the secret (the dedicated key-management page) must use
	// /api/entry/keys, which is gated to admin.
	EntryAPIKeys []APIKeyConfig `json:"entryAPIKeys,omitempty"`

	// EntryRules is the domain-routing rule list. Surfaced so the UI can edit
	// routing rules alongside the rest of the entry config.
	EntryRules []RuleConfig `json:"entryRules,omitempty"`
}

// ToSettings converts an internal Config into the wire Settings DTO. It maps
// health check timing from the Checker section (timeout_s) and the scheduler
// check interval. hasPassword is set when a non-empty password is configured.
func ToSettings(c *Config) Settings {
	subscription := c.Subscription
	subscription.UpdateIntervalHours = subscription.IntervalHours()
	engineConfig := c.Engine
	alertConfig := c.Alerts.Clone()
	templates := c.SubscriptionTemplates
	outbound := c.Outbound.Clone()
	s := Settings{
		Subscription:           &subscription,
		Engine:                 &engineConfig,
		Alerts:                 &alertConfig,
		Scenarios:              slices.Clone(c.Checker.Scenarios),
		ConnectTimeoutSeconds:  c.Entry.ConnectTimeoutS,
		HedgeDelayMilliseconds: c.Entry.HedgeDelayMs,
		ListenerProfiles:       CloneListenerProfiles(c.Entry.Profiles),
		SubscriptionTemplates:  &templates,
		CheckTargets:           slices.Clone(c.Checker.Targets),
		Outbound:               &outbound,
		SystemName:             c.SystemName,
		LogLevel:               c.LogLevel,
		EnableMetrics:          c.EnableMetrics,
		Mode:                   c.Mode,
		HTTPPort:               c.Entry.HTTPPort,
		SOCKSPort:              c.Entry.SOCKSPort,
		BindAddress:            c.Entry.BindAddress,
		AllowLan:               c.Entry.AllowLan,
		EnableMultiPort:        c.Entry.EnableMultiPort,
		PortRangeStart:         c.Entry.PortRangeStart,
		PortRangeEnd:           c.Entry.PortRangeEnd,
		Strategy:               c.Strategy,
		MaxRetries:             c.MaxRetries,
		RetryDelay:             c.RetryDelayMs,
		HealthCheckTimeout:     c.Checker.TimeoutS,
		UnhealthyThreshold:     c.UnhealthyThreshold,
		AutoBlacklist:          c.AutoBlacklist,
		AutoRefresh:            c.AutoRefresh,
		RefreshInterval:        c.RefreshIntervalH,
		RefreshOnStartup:       c.RefreshOnStartup,
		EnableGeoIP:            c.EnableGeoIP,
		GeoIPDatabase:          c.GeoIPDatabase,
		PreferredRegions:       c.PreferredRegions,
		SubToken:               c.Auth.SubToken,
		HasPassword:            c.Auth.Password != "",
		// PasswordIsDefault flags that the configured password is still the
		// well-known bootstrap default so the UI can show a "change it before
		// exposing the API" banner. We compare against this package's
		// DefaultPassword constant (which mirrors auth.DefaultPassword) rather
		// than importing auth — the config package must not depend on auth
		// (that would be an import cycle). Only set when a password is present.
		PasswordIsDefault: c.Auth.Password != "" && c.Auth.Password == DefaultPassword,
		EntryAPIKeys:      apiKeyNamesOnly(c.Entry.APIKeys),
		EntryRules:        append([]RuleConfig(nil), c.Entry.Rules...),
	}
	// Health check interval comes from the scheduler check interval (seconds).
	s.HealthCheckInterval = c.Scheduler.CheckIntervalS
	// Node TTL is surfaced so the UI can show/change it. 0 means disabled.
	s.NodeTTL = c.Scheduler.NodeTTLS
	if c.Scheduler.Cleanup != nil {
		policy := *c.Scheduler.Cleanup
		s.Cleanup = &policy
	}
	// Reaper interval is surfaced alongside NodeTTL so the UI can tune how
	// often expired nodes are swept.
	s.ReaperInterval = c.Scheduler.ReaperIntervalS
	return s
}

// apiKeyNamesOnly projects the entry API key list into a name-only view for the
// ordinary Settings DTO. The secret Key is dropped so GET /api/config (readable
// by every authenticated role) never leaks entry credentials; the admin-only
// /api/entry/keys endpoint is the sole source of key material.
func apiKeyNamesOnly(keys []APIKeyConfig) []APIKeyConfig {
	if len(keys) == 0 {
		return nil
	}
	out := make([]APIKeyConfig, 0, len(keys))
	for _, k := range keys {
		out = append(out, APIKeyConfig{ID: k.ClientID("default"), Name: k.Name, Policy: k.Policy})
	}
	return out
}

// ApplySettings merges typed settings; the API handles explicitly empty optional fields.
// The return value is a legacy hint. The API compares against startup configuration.
func ApplySettings(c *Config, s Settings) bool {
	if s.Subscription != nil {
		c.Subscription = *s.Subscription
	}
	if s.Engine != nil {
		c.Engine = *s.Engine
	}
	if s.Alerts != nil {
		c.Alerts = s.Alerts.Clone()
	}
	c.Checker.Scenarios = slices.Clone(s.Scenarios)
	c.Entry.ConnectTimeoutS = s.ConnectTimeoutSeconds
	c.Entry.HedgeDelayMs = s.HedgeDelayMilliseconds
	c.Entry.Profiles = CloneListenerProfiles(s.ListenerProfiles)
	if s.SubscriptionTemplates != nil {
		c.SubscriptionTemplates = *s.SubscriptionTemplates
	}
	c.Checker.Targets = slices.Clone(s.CheckTargets)
	if s.Outbound != nil {
		c.Outbound = s.Outbound.Clone()
	}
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
	// Typed callers cannot distinguish omitted optional fields from zero values.
	if s.SubToken != "" {
		c.Auth.SubToken = s.SubToken
	}
	if s.HealthCheckInterval > 0 {
		c.Scheduler.CheckIntervalS = s.HealthCheckInterval
	}
	if s.Cleanup != nil {
		policy := *s.Cleanup
		c.Scheduler.Cleanup = &policy
	}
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

	// Legacy hint for internal callers; the API compares against startup state.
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
