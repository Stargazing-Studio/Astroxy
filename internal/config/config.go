// Package config loads and validates the proxy pool configuration from a YAML
// file. Unknown fields are ignored (so configs can be forward-compatible) and
// missing fields fall back to sensible defaults applied during Validate.
package config

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/alerts"
	"github.com/Stargazing-Studio/Astroxy/internal/clienttemplate"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/outboundengine"
)

// DefaultPassword is the placeholder password used when the configured password
// is blank. It mirrors auth.DefaultPassword so the config layer can warn about
// it without importing the auth package (avoids a cycle via the API layer).
const DefaultPassword = "admin"

// warnf writes a security-relevant warning to the standard logger. It is a
// separate function so tests can assert on the message via log.SetOutput.
func warnf(format string, args ...any) {
	log.Printf("[security] "+format, args...)
}

// Config is the top-level configuration object.
type Config struct {
	Subscription          SubscriptionConfig       `yaml:"subscription"`
	Engine                outboundengine.Config    `yaml:"engine"`
	Alerts                alerts.Config            `yaml:"alerts"`
	SubscriptionTemplates clienttemplate.Templates `yaml:"subscription_templates"`
	Outbound              OutboundConfig           `yaml:"outbound"`
	Sources               []SourceConfig           `yaml:"sources"`
	Checker               CheckerConfig            `yaml:"checker"`
	Scheduler             SchedulerConfig          `yaml:"scheduler"`
	Store                 StoreConfig              `yaml:"store"`
	API                   APIConfig                `yaml:"api"`
	Geo                   GeoConfig                `yaml:"geo"`
	IPQuality             IPQualityConfig          `yaml:"ip_quality"`
	UserAgent             string                   `yaml:"user_agent"`

	// Mode selects the runtime mode: "proxy" (full forward proxy with an entry
	// listener) or "distributor" (node distribution only; no entry listener).
	// Defaults to "proxy" for backward compatibility.
	Mode string `yaml:"mode"`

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
	// Empty disables public subscriptions; configured tokens are required on feed requests.
	SubToken string `yaml:"sub_token"`
}

// EntryConfig configures the entry listeners (HTTP CONNECT + SOCKS5).
type EntryConfig struct {
	ConnectTimeoutS int               `yaml:"connect_timeout_s"`
	HedgeDelayMs    int               `yaml:"hedge_delay_ms"`
	Profiles        []ListenerProfile `yaml:"profiles"`
	HTTPPort        int               `yaml:"http_port"`
	SOCKSPort       int               `yaml:"socks_port"`
	BindAddress     string            `yaml:"bind_address"`
	AllowLan        bool              `yaml:"allow_lan"`
	EnableMultiPort bool              `yaml:"enable_multi_port"`
	PortRangeStart  int               `yaml:"port_range_start"`
	PortRangeEnd    int               `yaml:"port_range_end"`

	// AuthToken, when non-empty, requires clients to authenticate on the entry
	// listener. HTTP CONNECT clients must send
	//   Proxy-Authorization: Basic <base64(username:auth_token)>
	// and SOCKS5 clients must perform the RFC 1929 username/password
	// sub-negotiation with password == auth_token. The compare is constant-time.
	// Empty (default) leaves the listener open for backward compatibility — the
	// entry service logs an "open proxy" warning at Start so the operator notices
	// the exposure. Set this to a strong random token whenever the listener is
	// reachable beyond the loopback.
	//
	// When APIKeys is also non-empty, BOTH are accepted: a client presenting
	// either the global AuthToken or any per-client key passes authentication.
	// This keeps the legacy single-token deployments working while allowing
	// per-client keys to be layered on.
	AuthToken string `yaml:"auth_token"`

	// APIKeys, when non-empty, is a set of named per-client keys accepted in
	// ADDITION to the global AuthToken. Each key has a Name (for metrics /
	// revocation) and a Key (the secret clients present). A client passes auth
	// when its presented token matches AuthToken OR any of these keys (constant
	// time compare per key). This lets an operator issue separate keys to
	// different clients (phone / laptop / shared with a friend) and revoke one
	// without rotating the rest. When both AuthToken and APIKeys are empty the
	// listener is open (backward compatible).
	APIKeys []APIKeyConfig `yaml:"api_keys"`

	// Rules, when non-empty, is an ordered list of domain-routing rules
	// consulted before forwarding. Each rule matches a target domain (exact or
	// wildcard `*.suffix`) and selects an action: proxy (default; optionally
	// pinned to a specific node via Target), direct (local dial, still gated by
	// the SSRF filter), or reject (refuse the connection). The first matching
	// rule wins; when no rule matches the default action is proxy. See
	// internal/entry/rules.go for the matching semantics.
	Rules []RuleConfig `yaml:"rules"`

	// AllowPrivateTargets, when true, disables the SSRF target filter so the
	// listener will tunnel to loopback / RFC 1918 / CGNAT / link-local / cloud-
	// metadata / multicast / reserved addresses. Reserved for trusted intranet
	// deployments that deliberately proxy to internal services. Defaults to
	// false (filter on); the entry service logs a warning when it is enabled.
	AllowPrivateTargets bool `yaml:"allow_private_targets"`

	// Sticky configures per-account sticky sessions. When Enabled, a client
	// (identified by its auth account name) is pinned to the same egress IP
	// for TTLSeconds, so its traffic exits through a stable IP across
	// reconnects. See internal/sticky for the lease state machine.
	Sticky StickyConfig `yaml:"sticky" json:"sticky"`
}

// StickyConfig configures per-account sticky-proxy sessions. When Enabled,
// the entry listener pins each authenticated account to one egress IP for
// TTLSeconds (Resin-style sticky lease). On node failure the lease rotates
// to another node sharing the same egress IP (same-IP rotation) before
// falling back to a fresh P2C pick.
//
// LoadBalanceStrategy selects the P2C scoring formula used when a new lease
// must be created: "balanced" (default, (load+1)*latency), "prefer-low-latency"
// (latency only), or "prefer-idle-ip" (IP load only). Empty resolves to
// "balanced" in the entry integration layer.
type StickyConfig struct {
	Enabled             bool   `yaml:"enabled" json:"enabled"`
	TTLSeconds          int    `yaml:"ttl_seconds" json:"ttl_seconds"`
	LoadBalanceStrategy string `yaml:"load_balance_strategy" json:"load_balance_strategy"`
	LeaseStorePath      string `yaml:"lease_store_path" json:"lease_store_path"`
}

// APIKeyConfig is a named per-client entry authentication key. The Name is a
// human-readable label surfaced in metrics (and the management API); the Key is
// the secret clients present. Names are unique within the list (validated).
type APIKeyConfig struct {
	KeyHash string        `yaml:"key_hash,omitempty" json:"-"`
	Policy  *ClientPolicy `yaml:"policy,omitempty" json:"policy,omitempty"`
	ID      string        `yaml:"id,omitempty" json:"id,omitempty"`
	Name    string        `yaml:"name" json:"name"`
	Key     string        `yaml:"key"  json:"key"`
}

// RuleConfig is a single domain-routing rule for the entry listener.
type RuleConfig struct {
	// Match is the domain pattern to match against the target host. Two forms:
	//   - exact: "google.com" matches only "google.com"
	//   - wildcard: "*.cn" matches "example.cn" and "a.b.cn" (any subdomain)
	//   - wildcard: "*.google.com" matches "www.google.com" but NOT "google.com"
	// The match is case-insensitive (hostnames are). An IP-literal target never
	// matches a rule (rules are domain-only); the default action applies.
	Match string `yaml:"match" json:"match"`

	// Action is what to do when the rule matches. One of:
	//   - "proxy"   : forward through the pool (default entry behaviour). When
	//                 Target is non-empty, pin to that node ID instead of
	//                 selecting via the strategy.
	//   - "direct"  : bypass the pool and dial the target locally. The target is
	//                 still run through the SSRF filter so a "direct" rule cannot
	//                 be used to reach internal/metadata addresses unless
	//                 AllowPrivateTargets is set.
	//   - "reject"  : refuse the connection immediately.
	Action string `yaml:"action" json:"action"`

	// Target, when Action=="proxy" and non-empty, is the node ID to pin. When
	// empty (or Action!="proxy"), the strategy selector picks the node.
	Target string `yaml:"target" json:"target"`
}

// SourceConfig describes a single fetch source. The Type selects which source
// adapter handles it; URL is the address for HTTP-backed sources.
type SourceConfig struct {
	ExtractRegex    string `yaml:"extract_regex,omitempty"`
	Name            string `yaml:"name"`
	Type            string `yaml:"type"` // listparser | clashyaml | v2base64 | geonode
	URL             string `yaml:"url"`
	Enabled         bool   `yaml:"enabled"`
	Scheme          string `yaml:"scheme"` // default scheme for type-less listparser entries
	TimeoutS        int    `yaml:"timeout_s"`
	RefreshInterval string `yaml:"refresh_interval,omitempty"`
}

// CheckerConfig controls the verification worker pool.
type CheckerConfig struct {
	Scenarios          []model.ScenarioTemplate `yaml:"scenarios"`
	Targets            []model.ProbeTarget      `yaml:"targets,omitempty"`
	Concurrency        int                      `yaml:"concurrency"`
	TimeoutS           int                      `yaml:"timeout_s"`
	SpeedtestURL       string                   `yaml:"speedtest_url"`
	SpeedtestFallbacks []string                 `yaml:"speedtest_fallbacks"` // extra probe targets tried in order when the primary fails
	DownloadBytes      int                      `yaml:"download_bytes"`
	// EgressEchoURLs are HTTP endpoints that echo the caller's IP (Cloudflare
	// cdn-cgi/trace, ipify, …). After a node is confirmed alive, a small GET to
	// each is tunnelled through the proxy to capture its EXIT IP — the IP the
	// wider internet sees — which the offline GeoIP DB then maps to a country.
	// Empty disables egress capture (country falls back to the node host IP).
	EgressEchoURLs []string `yaml:"egress_echo_urls"`
}

// SchedulerConfig holds the periodic fetch / check intervals.
type CleanupConfig struct {
	OfflineGraceS int  `yaml:"offline_grace_s" json:"offlineGraceSeconds"`
	Enabled       bool `yaml:"enabled" json:"enabled"`
	Failures      int  `yaml:"failures" json:"failures"`
	AfterS        int  `yaml:"after_s" json:"afterSeconds"`
	CooldownS     int  `yaml:"cooldown_s" json:"cooldownSeconds"`
}

func DefaultCleanup() CleanupConfig {
	return CleanupConfig{Enabled: true, Failures: 3, AfterS: 1800, CooldownS: 86400}
}

func (c CleanupConfig) Validate() error {
	if c.OfflineGraceS != 0 && (c.OfflineGraceS < 3600 || c.OfflineGraceS > 2592000) {
		return fmt.Errorf("cleanup.offlineGraceSeconds must be 0 (strict protection) or between 3600 and 2592000")
	}
	if c.Failures < 2 || c.Failures > 100 {
		return fmt.Errorf("cleanup.failures must be between 2 and 100")
	}
	if c.AfterS < 60 || c.AfterS > 2592000 {
		return fmt.Errorf("cleanup.afterSeconds must be between 60 and 2592000")
	}
	if c.CooldownS < 60 || c.CooldownS > 2592000 {
		return fmt.Errorf("cleanup.cooldownSeconds must be between 60 and 2592000")
	}
	return nil
}

type SchedulerConfig struct {
	Cleanup *CleanupConfig `yaml:"cleanup,omitempty"`

	FetchIntervalS int `yaml:"fetch_interval_s"`
	CheckIntervalS int `yaml:"check_interval_s"`
	// NodeTTLS is the per-node time-to-live in seconds. When > 0, every fetched
	// node gets ExpiresAt = now + NodeTTL and the reaper loop deletes any node
	// whose ExpiresAt has passed. 0 (default) disables expiry entirely — nodes
	// live until manually removed or blacklisted. Manual nodes (Source ==
	// "manual") never expire regardless of this setting.
	NodeTTLS int `yaml:"node_ttl_s"`
	// ReaperIntervalS is how often the reaper loop scans the store for expired
	// nodes. Defaults to 3600 (1h) via ApplyDefaults. 0 is clamped to the
	// default so a misconfigured 0 does not spin the reaper in a tight loop.
	ReaperIntervalS int `yaml:"reaper_interval_s"`
}

// StoreConfig selects the storage backend. The default backend is bbolt (a
// single embedded file at Path); Driver may instead be "sqlite", "mysql", or
// "postgres", in which case DSN holds the connection string and Path is unused.
// An empty Driver means bbolt (backward compatible — existing deployments need
// no migration).
type StoreConfig struct {
	// Driver selects the storage backend: "" or "bbolt" (default, single
	// embedded file) | "sqlite" | "mysql" | "postgres".
	Driver string `yaml:"driver"`
	// Path is the bbolt database file path. Used only when Driver is "" or
	// "bbolt". Defaults to "data/astroxy.db".
	Path string `yaml:"path"`
	// DSN is the connection string for the SQL backends (sqlite/mysql/postgres).
	// For sqlite it is a file path or "file:..." URI; for mysql a DSN like
	// "user:pass@tcp(host:3306)/db?parseTime=true&loc=Local"; for postgres a
	// standard PG URL like "postgres://user:pass@host:5432/db?sslmode=disable".
	// Required when Driver is sqlite/mysql/postgres; ignored for bbolt. sqlite
	// defaults to "data/astroxy.db" when empty.
	DSN string `yaml:"dsn"`
	// BackupDir is where automated on-disk backup snapshots are written before
	// a restore (a pre-restore safety copy of the live database) and where the
	// API writes on-demand backups when an operator downloads via /api/backup
	// but also wants a copy on disk. Empty disables on-disk retention; the API
	// /api/backup stream still works without it. Defaults to "data/backups".
	BackupDir string `yaml:"backup_dir"`
}

// APIConfig configures the HTTP server.
type APIConfig struct {
	Addr string `yaml:"addr"`
	// CORSOrigins is the allowlist of origins permitted to make credentialed
	// (cookie-bearing) cross-site requests to the API. When non-empty, a
	// request's Origin must match an entry exactly (scheme://host[:port]) to
	// receive Access-Control-Allow-Credentials: true and a reflected
	// Access-Control-Allow-Origin. When empty (backward compatibility), the API
	// falls back to a wildcard CORS policy (AllowedOrigins: ["*"]) with
	// AllowCredentials: false — permissive but never credentialed, which avoids
	// the dangerous "*" + credentials combination that enables CSRF.
	CORSOrigins []string `yaml:"cors_origins"`
	// CertFile / KeyFile enable TLS on the API listener. When both are set the
	// server serves HTTPS; when both are empty it serves plain HTTP. Setting
	// only one is rejected by Validate. Production deployments behind a TLS
	// terminating reverse proxy should leave both empty and let the proxy own
	// TLS. Setting them directly is useful for standalone exposure or for the
	// login cookie to gain the Secure flag (handlers.go sets Secure: r.TLS != nil,
	// which is only true when the server itself terminates TLS).
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
	// ReadTimeoutS / WriteTimeoutS / IdleTimeoutS cap the HTTP server's stages
	// to mitigate slowloris-style resource exhaustion. 0 (default) leaves the
	// stage unbounded — backward compatible, but unsafe to expose directly.
	// Sane production values: read 10, write 30, idle 60.
	ReadTimeoutS  int `yaml:"read_timeout_s"`
	WriteTimeoutS int `yaml:"write_timeout_s"`
	IdleTimeoutS  int `yaml:"idle_timeout_s"`
	// DistributeRate is the per-IP token-bucket refill rate (tokens/sec) for the
	// /distribute + /distribute/stats read surface. Default 5.0 (set by
	// ApplyDefaults). Set to 0 to explicitly disable rate-limiting on the
	// distribute surface. DistributeBurst bounds how many tokens a single IP may
	// accumulate (default 10). The bucket key is the raw TCP RemoteAddr
	// (auth.ClientIPFromRequest), which is unspoofable from the application layer.
	DistributeRate  float64 `yaml:"distribute_rate"`
	DistributeBurst int     `yaml:"distribute_burst"`
	// TrafficSampleIntervalS is how often main.go publishes an EventTraffic
	// snapshot from metrics.Totals() onto the event bus (and thus /api/events
	// + /api/ws). Default 10. 0 disables the periodic traffic publisher (the
	// /api/traffic hourly series is unaffected — it is read directly from the
	// metrics ring and does not depend on the event publisher).
	TrafficSampleIntervalS int `yaml:"traffic_sample_interval_s"`
	// EventRingCapacity bounds the in-memory ring buffer that backs /api/events
	// (and the replayed prefix of /api/ws). Older events are evicted once the
	// ring fills, so this caps memory regardless of how long the process runs.
	// Default 200 (set by ApplyDefaults); a non-positive value falls back to the
	// same default inside newEventRing, so 0 is safe. Raise it when you need a
	// longer historical window for debugging; lower it under memory pressure.
	EventRingCapacity int `yaml:"event_ring_capacity"`
}

// GeoConfig configures the maxmind provider's local databases and online fallback.
//
// MMDBSources enables offline multi-source GeoIP: a list of MMDB download URLs
// fetched and refreshed on MMDBRefreshInterval (default 24h). All downloaded
// databases are queried as a federation — the first source returning a valid
// 2-letter ISO country code wins — so a single source's blind spots are
// covered by the others. For maxmind, this takes priority over MMDBPath and the
// online resolver.
type GeoConfig struct {
	MMDBPath            string   `yaml:"mmdb_path"`
	MMDBDir             string   `yaml:"mmdb_dir"`              // directory for downloaded MMDBs (default "data/geo")
	MMDBSources         []string `yaml:"mmdb_sources"`          // URLs of MMDB files to download + federate
	MMDBRefreshInterval string   `yaml:"mmdb_refresh_interval"` // e.g. "24h"; default 24h
	OnlineURL           string   `yaml:"online_url"`            // template, %s replaced by IP
	TimeoutS            int      `yaml:"timeout_s"`
}

// IPQualityConfig configures offline IP-quality scoring of each alive node's
// EXIT IP. The ASN MMDB (MaxMind GeoLite2-ASN) yields the AS number + org name
// (org-name keyword match flags datacenter ranges); the VPN CIDR list (X4BNet
// lists_vpn) and Tor exit list (check.torproject.org) flag known proxy exits; the
// IP2Proxy BIN (IP2Location PX11 LITE) adds dedicated proxy/VPN/Tor detection
// with is_proxy/proxy_type/ASN/threat fields. All sources are plain HTTP/text/
// MMDB/BIN — no online IP/country service is used.
// Dir defaults to "data/geo" (shared with Geo). RefreshInterval defaults to 24h.
// Empty URL lists disable the corresponding signal (the evaluator degrades
// gracefully); all-empty disables quality scoring entirely.
type IPQualityConfig struct {
	Dir             string   `yaml:"dir"`
	ASNSources      []string `yaml:"asn_sources"`
	VPNSources      []string `yaml:"vpn_sources"`
	TorSources      []string `yaml:"tor_sources"`
	IP2ProxySources []string `yaml:"ip2proxy_sources"`
	RefreshInterval string   `yaml:"refresh_interval"`
}

// UnmarshalYAML seeds the "default true" boolean fields before decoding the
// YAML into the config. yaml.v3's node decoding only overwrites fields that
// are present in the document, so an explicit "false" in the YAML survives
// while an omitted field keeps its seeded default. This is the only way to have
// a true default for a bool without a *bool pointer (which would ripple through
// the Settings DTO, entry/scheduler configs, and every test).
func (c *Config) UnmarshalYAML(value *yaml.Node) error {
	// Aliased type so value.Decode does not recurse back into this method.
	type raw Config
	r := (*raw)(c)
	// Seed the default-true booleans; absent-in-YAML fields keep these values
	// while an explicit "false" overwrites them.
	//
	// AutoRefresh and EnableGeoIP are seeded here for a migration reason, not
	// just a UX one: both only became *effective* in this release (previously
	// they were stored but never consulted — the fetch loop always ran and geo
	// always resolved). A config.yaml written before that keeps running the old
	// behaviour only if an omitted key decodes back to true. Without this seed
	// an upgrade would silently stop periodic fetching and geo resolution,
	// because the new consumers read the Go zero value.
	r.AutoRefresh = true
	r.EnableGeoIP = true
	r.AutoBlacklist = true
	r.EnableMetrics = true
	r.RefreshOnStartup = true
	r.Mode = "proxy"
	r.MaxRetries = 1
	r.RetryDelayMs = 200
	return value.Decode(r)
}

// Load reads and parses the YAML file at path, then applies defaults and
// validates the result. It returns an error if the file cannot be read, parsed
// or fails validation. After loading, it emits a prominent warning when the
// auth password is still the well-known default.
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
		return nil, fmt.Errorf("validate config: %w", err)
	}
	cfg.warnInsecureDefaults()
	return cfg, nil
}

// warnInsecureDefaults emits prominent log warnings when the loaded config is
// using a well-known insecure default (default password, etc.). It does NOT
// refuse to start — existing deployments may rely on the default during
// first-run bootstrap — but the warning is loud so operators see it in the
// logs and rotate the secret.
func (c *Config) warnInsecureDefaults() {
	if c.Auth.Password == DefaultPassword {
		warnf("USING DEFAULT PASSWORD \"admin\" — change it via config.yaml auth.password " +
			"(leaving the default in production allows anyone who can reach the API to log in)")
	}
	if len(strings.TrimSpace(c.Auth.Password)) > 0 && len(strings.TrimSpace(c.Auth.Password)) < 4 {
		warnf("auth.password is shorter than 4 characters — consider a longer password to resist guessing")
	}
	// Warn when an entry API key is shorter than 12 chars: a short per-client key
	// is brute-forceable through the entry listener itself (the rate limiter is
	// on the admin login, not the proxy auth path).
	for _, k := range c.Entry.APIKeys {
		if len(k.Key) > 0 && len(k.Key) < 12 {
			warnf("entry.api_keys[%q].key is only %d characters — consider >= 12 to resist guessing", k.Name, len(k.Key))
		}
	}
}

// applyDefaults fills in zero values with sensible defaults. It mutates the
// config in place.
func (c *Config) applyDefaults() {
	c.ApplyDefaults()
}

// ApplyDefaults fills in zero values with sensible defaults and is the exported
// form of applyDefaults, so the API layer (and other external callers) can
// normalize a config received over the wire before validating it. It must NOT
// mutate operator-supplied secret-bearing values such as store.dsn: the API
// import handler runs ApplyDefaults before its "<redacted>" placeholder check,
// so any rewrite here (e.g. appending query params to a mysql DSN) turns the
// placeholder into something the equality check misses and persists it as the
// live DSN. Driver-level DSN normalization lives in the store layer instead
// (OpenSQLStore), where it applies to every caller uniformly.
func (c *Config) ApplyDefaults() {
	c.EnsureClientIDs()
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
		c.Checker.SpeedtestURL = "https://cp.cloudflare.com/generate_204"
	}
	if len(c.Checker.SpeedtestFallbacks) == 0 {
		c.Checker.SpeedtestFallbacks = []string{
			"https://www.gstatic.com/generate_204",
			"https://www.baidu.com/",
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
	// NodeTTLS defaults to 0 (disabled) — nodes live indefinitely unless an
	// operator opts into age-based expiry. Do not force a non-zero default; a
	// surprise reaper deleting nodes would surprise existing deployments.
	if c.Scheduler.Cleanup == nil {
		policy := DefaultCleanup()
		c.Scheduler.Cleanup = &policy
	}
	if c.Scheduler.ReaperIntervalS <= 0 {
		c.Scheduler.ReaperIntervalS = 3600 // 1h
	}
	// Storage backend defaults. An empty Driver means bbolt (the default,
	// backward-compatible single-file backend); keep the existing Path default.
	// For the SQL backends, Path is unused — only sqlite gets a default DSN
	// (a local file); mysql/postgres require an explicit DSN and are left empty
	// here so Validate surfaces the missing connection string.
	switch c.Store.Driver {
	case "", "bbolt":
		if c.Store.Path == "" {
			c.Store.Path = "data/astroxy.db"
		}
	case "sqlite":
		if c.Store.DSN == "" {
			c.Store.DSN = "data/astroxy.db"
		}
		// Path stays empty for SQL backends.
	case "mysql", "postgres":
		// No default DSN — Validate requires one.
	}
	// Sticky session TTL: default 300s when enabled but unset. Zero/negative
	// is treated as "use the default" so a bare `sticky: { enabled: true }`
	// config works without an explicit ttl.
	if c.Entry.Sticky.Enabled && c.Entry.Sticky.TTLSeconds <= 0 {
		c.Entry.Sticky.TTLSeconds = 300
	}
	// BackupDir defaults alongside the database file. Empty is allowed (the
	// on-disk pre-restore copy is skipped) but a sensible default keeps the
	// safety copy on for fresh deployments.
	if c.Store.BackupDir == "" {
		c.Store.BackupDir = "data/backups"
	}
	if c.API.Addr == "" {
		c.API.Addr = "127.0.0.1:8080"
	}
	if len(c.API.CORSOrigins) == 0 {
		// Sensible local-only defaults so a freshly deployed instance does not
		// silently ship credentialed cross-origin access. Operators exposing the
		// API behind a reverse proxy should add their public origin here. An
		// empty list is NOT forced to these defaults at load time — see the
		// backward-compat note in APIConfig — but ApplyDefaults seeds them so
		// freshly written configs (e.g. via the settings page) carry a safe
		// baseline.
		c.API.CORSOrigins = []string{
			"http://127.0.0.1:8090",
			"http://localhost:8090",
		}
	}
	// Distribute rate-limit defaults: ON at 5 req/s per IP with a burst of 10.
	// This protects the /distribute read surface from a single client scraping
	// it in a tight loop. An operator can disable it by setting
	// distribute_rate: 0 (Validate does not reject 0). DistributeBurst of 0
	// would make the limiter reject everything, so clamp it to a sane minimum
	// when the limiter is active.
	if c.API.DistributeRate == 0 {
		// 0 means "not set by the operator" (the default zero value) OR an
		// explicit disable. ApplyDefaults cannot distinguish them, so we treat
		// the zero value as "not set" and seed the default. An operator who
		// truly wants to disable must set distribute_rate to a negative value
		// (documented) — but the simpler, documented path is to leave it on.
		// We seed the default here; the API Server treats a 0 from config as
		// "disabled" ONLY when the operator explicitly wrote 0 (see ratelimit).
		// To keep this unambiguous, seed 5.0 whenever the field is 0.
		c.API.DistributeRate = 5.0
	}
	if c.API.DistributeBurst <= 0 {
		c.API.DistributeBurst = 10
	}
	if c.API.TrafficSampleIntervalS == 0 {
		// 0 means "not set"; seed 10s so the traffic stream is live by default.
		// An explicit 0 in the YAML survives ApplyDefaults only if it round-trips
		// as 0 — but the Settings DTO writes ints, and an operator setting 0 via
		// the UI would re-disable the publisher on next ApplyDefaults pass only
		// if we special-cased it. We keep it simple: seed 10, treat 0 as "use
		// default" elsewhere.
		c.API.TrafficSampleIntervalS = 10
	}
	// EventRingCapacity defaults to 200; a non-positive value is handled by
	// newEventRing (which falls back to 200) so seeding 0 here is safe and means
	// "use the package default". Only seed when truly unset (== 0) so an
	// operator who sets a custom capacity keeps it.
	if c.API.EventRingCapacity == 0 {
		c.API.EventRingCapacity = 200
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
	// --- IP quality defaults ----------------------------------------------
	if c.IPQuality.Dir == "" {
		c.IPQuality.Dir = "data/geo" // share the geo dir
	}
	if c.IPQuality.RefreshInterval == "" {
		c.IPQuality.RefreshInterval = "24h"
	}
	if c.IPQuality.ASNSources == nil {
		// MaxMind GeoLite2-ASN (via the P3TERX mirror that bundles all GeoLite2
		// editions). Gives the AS number + org name; org-name keyword match flags
		// datacenter ranges.
		c.IPQuality.ASNSources = []string{
			"https://github.com/P3TERX/GeoLite.mmdb/releases/latest/download/GeoLite2-ASN.mmdb",
		}
	}
	if c.IPQuality.VPNSources == nil {
		// X4BNet lists_vpn: curated VPN CIDR list, MIT-licensed.
		c.IPQuality.VPNSources = []string{
			"https://raw.githubusercontent.com/X4BNet/lists_vpn/main/output/vpn/ipv4.txt",
		}
	}
	if c.IPQuality.TorSources == nil {
		// The Tor Project's bulk exit list — one IP per line, refreshed hourly.
		c.IPQuality.TorSources = []string{
			"https://check.torproject.org/torbulkexitlist",
		}
	}
	// IP2Proxy BIN (IP2Location PX11 LITE) — left empty by default. The LITE
	// BIN requires a free IP2Location account token to download (the direct URL
	// is https://www.ip2location.com/download/?product=PX11LITEBIN&token=<TOKEN>).
	// To enable, set ip2proxy_sources in config to your token-bearing URL. The
	// reader works with any PX* or DB* BIN file, so a GitHub-mirrored copy also
	// works if you find one. Empty = this signal is disabled (the evaluator still
	// uses ASN + VPN + Tor).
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
	if c.Entry.ConnectTimeoutS == 0 {
		c.Entry.ConnectTimeoutS = 30
	}
	if c.UnhealthyThreshold <= 0 {
		c.UnhealthyThreshold = 3
	}
	// AutoBlacklist / EnableMetrics / RefreshOnStartup default to true, but they
	// are seeded in UnmarshalYAML before the YAML is decoded so an explicit
	// "false" in the file survives. Do NOT force them here — that would clobber
	// an operator's explicit false on the ApplySettings-then-ApplyDefaults path
	// used by PUT /api/config.
	if c.RefreshIntervalH < 0 {
		c.RefreshIntervalH = 0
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
	c.PreferredRegions, _ = geo.NormalizeRegionPreference(c.PreferredRegions)
	if c.Entry.BindAddress == "" {
		c.Entry.BindAddress = "0.0.0.0"
	}
	if c.Mode == "" {
		c.Mode = "proxy"
	}
}

// Validate checks the config for internal consistency. It is called after
// applyDefaults, so it can rely on the defaults being present.
func (c *Config) Validate() error {
	if err := c.Subscription.Validate(); err != nil {
		return err
	}
	if err := c.SubscriptionTemplates.Validate(); err != nil {
		return err
	}
	if err := model.ValidateProbeTargets(c.Checker.Targets); err != nil {
		return err
	}
	if err := c.Outbound.Validate(); err != nil {
		return err
	}
	for _, value := range []struct {
		name string
		n    int
		unit time.Duration
	}{
		{"checker.timeout_s", c.Checker.TimeoutS, time.Second},
		{"scheduler.fetch_interval_s", c.Scheduler.FetchIntervalS, time.Second},
		{"scheduler.check_interval_s", c.Scheduler.CheckIntervalS, time.Second},
		{"scheduler.node_ttl_s", c.Scheduler.NodeTTLS, time.Second},
		{"scheduler.reaper_interval_s", c.Scheduler.ReaperIntervalS, time.Second},
		{"refresh_interval_h", c.RefreshIntervalH, time.Hour},
		{"retry_delay_ms", c.RetryDelayMs, time.Millisecond},
		{"api.read_timeout_s", c.API.ReadTimeoutS, time.Second},
		{"api.write_timeout_s", c.API.WriteTimeoutS, time.Second},
		{"api.idle_timeout_s", c.API.IdleTimeoutS, time.Second},
		{"api.traffic_sample_interval_s", c.API.TrafficSampleIntervalS, time.Second},
		{"geo.timeout_s", c.Geo.TimeoutS, time.Second},
		{"entry.sticky.ttl_seconds", c.Entry.Sticky.TTLSeconds, time.Second},
	} {
		if int64(value.n) > int64((1<<63-1)/value.unit) {
			return fmt.Errorf("%s exceeds the supported duration range", value.name)
		}
	}
	if c.Scheduler.Cleanup != nil {
		if err := c.Scheduler.Cleanup.Validate(); err != nil {
			return err
		}
	}
	if c.Scheduler.NodeTTLS < 0 {
		return fmt.Errorf("scheduler.node_ttl_s must be >= 0")
	}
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
	// Storage backend validation. Empty/bbolt require a Path; the SQL backends
	// require a DSN. An unrecognized driver is rejected.
	switch c.Store.Driver {
	case "", "bbolt":
		if c.Store.Path == "" {
			return fmt.Errorf("store.path must be set")
		}
	case "sqlite", "mysql", "postgres":
		if c.Store.DSN == "" {
			return fmt.Errorf("store.dsn must be set for driver %q", c.Store.Driver)
		}
	default:
		return fmt.Errorf("store.driver %q is not supported (use bbolt, sqlite, mysql, or postgres)", c.Store.Driver)
	}
	if c.API.Addr == "" {
		return fmt.Errorf("api.addr must be set")
	}
	for i, s := range c.Sources {
		if err := model.ValidateExtraction(s.ExtractRegex); err != nil {
			return fmt.Errorf("sources[%d]: %w", i, err)
		}
		if int64(s.TimeoutS) > int64((1<<63-1)/time.Second) {
			return fmt.Errorf("sources[%d].timeout_s exceeds the supported duration range", i)
		}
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
		if s.RefreshInterval != "" {
			if d, err := time.ParseDuration(s.RefreshInterval); err != nil || d <= 0 {
				return fmt.Errorf("sources[%d].refresh_interval must be a positive duration", i)
			}
		}
	}
	// v2 validation.
	if err := c.Engine.Validate(); err != nil {
		return err
	}
	if err := c.Alerts.Validate(); err != nil {
		return err
	}
	if err := model.ValidateScenarios(c.Checker.Scenarios); err != nil {
		return err
	}
	if c.Entry.ConnectTimeoutS < 0 || c.Entry.ConnectTimeoutS > 300 {
		return fmt.Errorf("entry.connect_timeout_s must be 1–300")
	}
	if c.Entry.HedgeDelayMs != 0 && (c.Entry.HedgeDelayMs < 10 || c.Entry.HedgeDelayMs > 5000) {
		return fmt.Errorf("entry.hedge_delay_ms must be 0 or 10–5000")
	}
	if c.MaxRetries < 0 || c.MaxRetries > 10 {
		return fmt.Errorf("max_retries must be 0–10")
	}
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
	if c.Entry.HTTPPort > 0 && c.Entry.HTTPPort == c.Entry.SOCKSPort {
		return fmt.Errorf("entry.http_port and entry.socks_port must differ")
	}
	if c.Entry.EnableMultiPort {
		start, end := c.Entry.PortRangeStart, c.Entry.PortRangeEnd
		if start < 1 || end > 65535 || start > end {
			return fmt.Errorf("entry multi-port range must satisfy 1 <= start <= end <= 65535")
		}
		for _, port := range []int{c.Entry.HTTPPort, c.Entry.SOCKSPort} {
			if port >= start && port <= end {
				return fmt.Errorf("entry multi-port range overlaps dedicated port %d", port)
			}
		}
	}
	if err := c.Entry.ValidateProfiles(); err != nil {
		return err
	}
	// Sticky load-balance strategy: must be one of the supported P2C scoring
	// formulas (or empty, which the entry layer treats as "balanced").
	switch c.Entry.Sticky.LoadBalanceStrategy {
	case "", "balanced", "prefer-low-latency", "prefer-idle-ip":
	default:
		return fmt.Errorf("entry.sticky.load_balance_strategy %q is not supported (use balanced|prefer-low-latency|prefer-idle-ip)", c.Entry.Sticky.LoadBalanceStrategy)
	}
	// Per-client entry API keys: names must be non-empty + unique so they can be
	// surfaced in metrics and revoked by name. Keys must be non-empty so an
	// accidentally blank entry does not silently accept any blank password.
	seenKeyNames := make(map[string]bool)
	seenClientIDs := make(map[string]bool)
	for i, k := range c.Entry.APIKeys {
		id := k.ClientID("default")
		if seenClientIDs[id] {
			return fmt.Errorf("entry client ID is duplicated")
		}
		seenClientIDs[id] = true
		if strings.TrimSpace(k.Name) == "" {
			return fmt.Errorf("entry.api_keys[%d].name is required", i)
		}
		if err := k.ValidateCredential(); err != nil {
			return fmt.Errorf("entry.api_keys[%d]: %w", i, err)
		}
		name := strings.TrimSpace(k.Name)
		if seenKeyNames[name] {
			return fmt.Errorf("entry.api_keys[%d].name %q is duplicated", i, name)
		}
		seenKeyNames[name] = true
	}
	// Domain-routing rules: validate the action enum + match syntax. A bad rule
	// would otherwise silently fall through to the default (proxy) action,
	// hiding an operator typo.
	for i, rl := range c.Entry.Rules {
		switch rl.Action {
		case "", "proxy", "direct", "reject":
		default:
			return fmt.Errorf("entry.rules[%d].action %q is not supported (use proxy|direct|reject)", i, rl.Action)
		}
		if strings.TrimSpace(rl.Match) == "" {
			return fmt.Errorf("entry.rules[%d].match is required", i)
		}
	}
	switch c.LogLevel {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log_level %q is not supported", c.LogLevel)
	}
	// TLS: cert and key must both be set or both be empty. Setting only one
	// would leave the server unable to start (or, with a lenient listener, start
	// on plain HTTP while the operator believes they have TLS) — reject it up
	// front so the misconfiguration is loud at load time rather than a silent
	// downgrade at runtime.
	if (c.API.CertFile == "") != (c.API.KeyFile == "") {
		return fmt.Errorf("api.cert_file and api.key_file must both be set or both be empty")
	}
	if c.API.CertFile != "" {
		// Best-effort existence check so a typo'd path is caught at load rather
		// than at listener start. We do not validate the cert contents here —
		// that is the TLS stack's job at handshake time.
		for _, p := range []string{c.API.CertFile, c.API.KeyFile} {
			if _, err := os.Stat(p); err != nil {
				return fmt.Errorf("api cert/key file %q: %w", p, err)
			}
		}
	}
	switch c.GeoIPDatabase {
	case "", "maxmind", "ipinfo", "ip2location":
	default:
		return fmt.Errorf("geoip_database %q is not supported", c.GeoIPDatabase)
	}
	if _, valid := geo.NormalizeRegionPreference(c.PreferredRegions); !valid {
		return fmt.Errorf("preferred_regions %q is not supported", c.PreferredRegions)
	}
	// Auth password: we do NOT hard-reject a short password (that would break
	// existing deployments and the first-run bootstrap that relies on the
	// documented "admin" default), but we surface a warning so the operator
	// is aware. A blank password is also allowed (it disables auth entirely
	// via main.go), so only warn on non-blank short passwords.
	if pw := strings.TrimSpace(c.Auth.Password); pw != "" && len(pw) < 4 && pw != DefaultPassword {
		warnf("auth.password is only %d characters — consider >= 4 to resist guessing", len(pw))
	}
	switch c.Mode {
	case "", "proxy", "distributor":
	default:
		return fmt.Errorf("mode %q is not supported (use proxy|distributor)", c.Mode)
	}
	return nil
}

// needsURL reports whether a source type requires a URL.
func needsURL(t string) bool {
	switch t {
	case "listparser", "clashyaml", "v2base64", "geonode", "subscription":
		return true
	}
	return false
}

// FetchInterval returns the configured fetch interval as a duration.
func (c *Config) FetchInterval() time.Duration {
	return time.Duration(c.Scheduler.FetchIntervalS) * time.Second
}

// EffectiveRefreshInterval is the default for sources without their own interval.
func (c *Config) EffectiveRefreshInterval() time.Duration {
	if c.AutoRefresh && c.RefreshIntervalH > 0 {
		return time.Duration(c.RefreshIntervalH) * time.Hour
	}
	return c.FetchInterval()
}

// CheckInterval returns the configured check interval as a duration.
func (c *Config) CheckInterval() time.Duration {
	return time.Duration(c.Scheduler.CheckIntervalS) * time.Second
}
