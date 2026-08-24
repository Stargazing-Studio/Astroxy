// Package model defines the core data structures used across the proxy pool.
// Proxy, RawProxy, Group, Stats and Health describe the entities that flow
// through the source → checker → store pipeline.
package model

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
	"time"
)

// --- Schemes ---------------------------------------------------------------

// Supported proxy schemes. These constants are used throughout the codebase
// to identify the kind of proxy being parsed, checked or stored.
const (
	SchemeHTTP      = "http"
	SchemeHTTPS     = "https"
	SchemeSocks5    = "socks5"
	SchemeSocks4    = "socks4"
	SchemeSS        = "ss"
	SchemeVMess     = "vmess"
	SchemeTrojan    = "trojan"
	SchemeHysteria2 = "hysteria2" // hy2: QUIC-based, see proxydial/hysteria2.go
	SchemeAnyTLS    = "anytls"    // TLS 1.3 + padding framing, see proxydial/anytls.go
	SchemeVLESS     = "vless"     // vless: TLS/TCP + reality, see proxydial/vless.go
	SchemeTUIC      = "tuic"      // tuic: QUIC-based; import/dedup only (no in-process probe)
)

// --- Anonymity -------------------------------------------------------------

// Anonymity classification produced by the checker based on the response
// headers observed while requesting through the proxy.
const (
	AnonymityTransparent = "transparent" // original IP leaked (X-Forwarded-For == client)
	AnonymityAnonymous   = "anonymous"   // proxy used but IP hidden (Via present, no XFF)
	AnonymityElite       = "elite"       // no proxy headers at all
	AnonymityUnknown     = "unknown"     // not yet classified
)

// --- Node status -----------------------------------------------------------

// NodeStatus is the lifecycle state of a proxy node as surfaced through the
// v2 API. It is derived from the checker's Alive flag plus explicit
// blacklist/disable markers stored on the Proxy (see StatusFromChecks).
type NodeStatus string

// Node status constants matching API_CONTRACT.md §3.
const (
	StatusHealthy     NodeStatus = "healthy"     // alive and reachable
	StatusPending     NodeStatus = "pending"     // not yet checked
	StatusUnavailable NodeStatus = "unavailable" // checked and failed
	StatusBlacklisted NodeStatus = "blacklisted" // manual / auto blacklist
	StatusDisabled    NodeStatus = "disabled"    // operator disabled
)

// --- Speed tiers -----------------------------------------------------------

// SpeedTier constants group proxies by measured latency.
const (
	TierUltraFast = "ultrafast" // < 200 ms
	TierFast      = "fast"      // < 500 ms
	TierMedium    = "medium"    // < 1500 ms
	TierSlow      = "slow"      // >= 1500 ms
	TierAuto      = "auto"      // fallback / unknown
)

// SpeedTier maps a latency in milliseconds to a symbolic speed tier. Latencies
// of 0 or less (unmeasured) collapse to the "auto" fallback tier.
func SpeedTier(latencyMs int) string {
	switch {
	case latencyMs <= 0:
		return TierAuto
	case latencyMs < 200:
		return TierUltraFast
	case latencyMs < 500:
		return TierFast
	case latencyMs < 1500:
		return TierMedium
	default:
		return TierSlow
	}
}

// --- Structs ---------------------------------------------------------------

// RawProxy is the unverified representation of a proxy as produced by a source.
// It carries only the fields that can be inferred from the source material;
// the checker enriches it into a full Proxy before storing.
type RawProxy struct {
	Host     string
	Port     int
	Scheme   string
	Username string
	Password string
	Raw      string // original line / URI, kept for debugging and Clash output
	Source   string // name of the source that produced this raw proxy

	// Transport carries parsed vmess/ss transport options (ws/grpc/tls/sni,
	// cipher, plugin-opts) so a node fetched from a Clash or v2base64 source
	// round-trips into the generated Clash YAML with its transport intact. It
	// is nil for schemes/fields that carry no transport metadata.
	Transport *Transport
}

// Transport captures the vmess/ss transport fields needed to faithfully
// re-emit a node into a Clash subscription. It is JSON-serializable so it
// survives store persistence. Fields are optional; zero values are omitted on
// output by the Clash builder.
type Transport struct {
	Network     string            `json:"network,omitempty"`      // ws|grpc|tcp|h2|...
	Cipher      string            `json:"cipher,omitempty"`       // ss cipher
	Plugin      string            `json:"plugin,omitempty"`       // ss plugin name
	PluginOpts  map[string]any    `json:"plugin_opts,omitempty"`  // ss plugin-opts
	WSPath      string            `json:"ws_path,omitempty"`      // ws-opts.path
	WSHeaders   map[string]string `json:"ws_headers,omitempty"`   // ws-opts.headers
	GRPCService string            `json:"grpc_service,omitempty"` // grpc-opts.grpc-service-name
	TLS         bool              `json:"tls,omitempty"`          // tls
	SNI         string            `json:"sni,omitempty"`          // servername / sni
	SkipCert    bool              `json:"skip_cert,omitempty"`    // skip-cert-verify
	HTTPOpts    map[string]any    `json:"http_opts,omitempty"`    // http-opts (raw)
	H2Opts      map[string]any    `json:"h2_opts,omitempty"`      // h2-opts (raw)
	ALPN        []string          `json:"alpn,omitempty"`         // hy2/anytls/trojan alpn

	// Hysteria 2 (hy2) transport. up/down are bandwidth hints (e.g. "100 Mbps");
	// obfs is the obfuscation type (salamander); obfsPassword its password; ports
	// is the optional port-hopping range; fastOpen toggles TCP/QUIC fast-open.
	Up           string `json:"hy2_up,omitempty"`
	Down         string `json:"hy2_down,omitempty"`
	Obfs         string `json:"hy2_obfs,omitempty"`
	ObfsPassword string `json:"hy2_obfs_password,omitempty"`
	Ports        string `json:"hy2_ports,omitempty"`
	FastOpen     bool   `json:"hy2_fast_open,omitempty"`

	// anyTLS transport. clientID is the optional client id; idleSessions is the
	// idle-session pool size hint (Clash key: idle-sessions).
	ClientID     string `json:"anytls_client_id,omitempty"`
	IdleSessions int    `json:"anytls_idle_sessions,omitempty"`

	// VLESS / reality transport. Flow is the XTLS/reality flow control marker
	// (e.g. "xtls-rprx-vision"); PublicKey/ShortID are the reality server public
	// key and short-id (hex); SPX is the reality spiderX path; Fingerprint is
	// the uTLS fingerprint (chrome/firefox/...). For non-reality vless, only
	// Flow may be set (vision). Used by proxydial/vless.go for the real probe.
	Flow        string `json:"vless_flow,omitempty"`
	PublicKey   string `json:"vless_public_key,omitempty"`
	ShortID     string `json:"vless_short_id,omitempty"`
	SPX         string `json:"vless_spx,omitempty"`
	Fingerprint string `json:"vless_fingerprint,omitempty"`
}

// Proxy is the fully-verified, stored representation of a proxy.
//
// The v2 API contract distinguishes a node's lifecycle Status
// (healthy/pending/unavailable/blacklisted/disabled) from the checker's
// boolean Alive flag. Status is derived: blacklist and disabled are explicit
// operator/auto markers (Blacklisted / Enabled fields), while healthy /
// unavailable / pending come from the check history (Alive, LastCheck). The
// traffic and connection counters are maintained by the entry listener and
// metrics packages.
type Proxy struct {
	ID          string // stable hash of host:port:scheme
	Host        string
	Port        int
	Scheme      string
	Username    string
	Password    string
	Source      string // name of the source that produced this proxy
	Country     string // ISO-3166 alpha-2 code, e.g. "US"
	CountryName string // human-readable country name
	Region      string // derived region (Asia Pacific / Europe / ...)
	Alive       bool
	LatencyMs   int
	SpeedKBps   float64
	Anonymity   string
	LastCheck   time.Time
	LastSeen    time.Time
	CreatedAt   time.Time
	// ExpiresAt is the absolute expiry timestamp managed by the node TTL reaper
	// (scheduler reaperLoop). A zero value means "never expires" — this is the
	// default for manually-added nodes and when scheduler.NodeTTL is 0. When
	// non-zero and in the past, reaperLoop deletes the node via store.DeleteStale.
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Raw       string
	Tags      []string

	// --- v2 API contract fields -------------------------------------------

	// Name is the human label shown in the UI; falls back to host:port when
	// empty. For subscription-sourced nodes this is the original node name.
	Name string

	// Status is the explicit lifecycle state. It is derived via
	// StatusFromChecks when not set, but blacklist / disabled are persisted
	// here so they survive restarts.
	Status NodeStatus

	// Enabled reports whether the operator has enabled the node for the
	// entry listener. Disabled nodes never serve traffic.
	Enabled bool

	// SuccessCount / FailureCount are cumulative check + forward outcomes.
	SuccessCount int
	FailureCount int

	// UploadTotal / DownloadTotal are cumulative bytes forwarded through
	// the entry listener for this node.
	UploadTotal   uint64
	DownloadTotal uint64

	// ActiveConnections is the live in-flight connection count maintained
	// by the entry listener.
	ActiveConnections int

	// LatestError is the most recent failure message (check or forward).
	LatestError string

	// LastSuccessAt / LastFailureAt timestamp the last good / bad outcome.
	LastSuccessAt time.Time
	LastFailureAt time.Time

	// Transport carries parsed vmess/ss transport options so a node fetched
	// from a Clash or v2base64 source round-trips into the generated Clash
	// YAML with its transport intact. Nil when not applicable.
	Transport *Transport

	// --- IP quality (offline-scored after liveness) ----------------------

	// IPQualityScore is the 0-100 quality score of the node's EXIT IP (100 =
	// residential, lower = datacenter/vpn/tor). 0 means "not evaluated" (the
	// node was dead or no IP-quality DB was loaded). See internal/ipquality.
	IPQualityScore int
	// IPQualityType is the quality label: residential / datacenter / vpn / tor
	// / proxy / unknown. Empty when not evaluated.
	IPQualityType string
	// ASN is the exit IP's Autonomous System number (0 when unknown).
	ASN int
	// ASOrg is the exit IP's AS organization name ("" when unknown).
	ASOrg string
}

// Health is a compact summary of a proxy's last check result, suitable for
// embedding in API responses or log entries.
type Health struct {
	Alive     bool      `json:"alive"`
	LatencyMs int       `json:"latency_ms"`
	SpeedKBps float64   `json:"speed_kbps"`
	Anonymity string    `json:"anonymity"`
	LastCheck time.Time `json:"last_check"`
}

// Group is a logical bucket of proxies keyed by country and speed tier. The
// clash generator and API use these to expose selector groups.
type Group struct {
	Country     string
	CountryName string
	SpeedTier   string
	ProxyIDs    []string
}

// Stats is an aggregate snapshot of the store, surfaced through the API.
type Stats struct {
	Total     int            `json:"total"`
	Alive     int            `json:"alive"`
	ByCountry map[string]int `json:"by_country"`
	ByTier    map[string]int `json:"by_tier"`
	ByScheme  map[string]int `json:"by_scheme"`
}

// --- Helpers ---------------------------------------------------------------

// ProxyID returns a stable, hex-encoded SHA-1 hash for a given host, port and
// scheme. The same triple always maps to the same ID, so checks and store
// writes can deduplicate safely.
func ProxyID(host string, port int, scheme string) string {
	// Normalize the scheme to lower-case so http/HTTP collide as expected.
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	key := strings.ToLower(strings.TrimSpace(host)) + ":" + itoa(port) + ":" + scheme
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])
}

// itoa is a tiny dependency-free int → string helper.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	negative := false
	if n < 0 {
		negative = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// --- Status / region / rate helpers ----------------------------------------

// StatusFromChecks derives a node's lifecycle Status from its explicit markers
// (Blacklisted/Enabled take priority) and check history. A proxy with no
// LastCheck is pending; one whose last check failed is unavailable; otherwise
// healthy. The p.Status field is consulted first for blacklist/disabled so an
// operator's explicit choice is preserved across check runs.
func (p Proxy) StatusFromChecks() NodeStatus {
	switch p.Status {
	case StatusBlacklisted, StatusDisabled:
		return p.Status
	}
	if !p.Enabled {
		return StatusDisabled
	}
	if p.LastCheck.IsZero() {
		return StatusPending
	}
	if p.Alive {
		return StatusHealthy
	}
	return StatusUnavailable
}

// CurrentStatus returns the node's effective Status, using StatusFromChecks
// when the explicit Status field is empty and falling back to derived state.
// This is the value the API surfaces.
func (p Proxy) CurrentStatus() NodeStatus {
	if p.Status != "" {
		// Preserve explicit blacklist / disabled; for other explicit values
		// still re-derive so a recovered node becomes healthy again.
		if p.Status == StatusBlacklisted || p.Status == StatusDisabled {
			return p.Status
		}
	}
	return p.StatusFromChecks()
}

// SuccessRate returns the fraction of successful outcomes in [0,1]. Returns 0
// when there is no history. It is used by the API diagnostics + sort.
func (p Proxy) SuccessRate() float64 {
	total := p.SuccessCount + p.FailureCount
	if total <= 0 {
		return 0
	}
	return float64(p.SuccessCount) / float64(total)
}

// DisplayName returns the node's human label, falling back to host:port.
func (p Proxy) DisplayName() string {
	if p.Name != "" {
		return p.Name
	}
	if p.Raw != "" {
		return p.Raw
	}
	return p.Host + ":" + itoa(p.Port)
}

// AnonymityOrUnknown returns the anonymity classification, defaulting to
// "unknown" when never set (so the API always emits a contract value).
func (p Proxy) AnonymityOrUnknown() string {
	if p.Anonymity == "" {
		return AnonymityUnknown
	}
	return p.Anonymity
}
