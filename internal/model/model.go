// Package model defines the core data structures used across the proxy pool.
// Proxy, RawProxy, Group, Stats and Health describe the entities that flow
// through the source → checker → store pipeline.
package model

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound mirrors store.ErrNotFound. It is declared here so the
// store-agnostic migration helper below can classify a missing row without
// importing internal/store (store imports model).
var ErrNotFound = errors.New("not found")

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

// Anonymity requires evidence from the request received by a trusted echo service.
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

// Latency tier thresholds (milliseconds) used by SpeedTier. These match the
// bands documented in API_CONTRACT.md §2; changing them changes the API
// contract for the `tier` filter and `byTier` aggregate.
const (
	latencyUltraFastMs = 200
	latencyFastMs      = 500
	latencyMediumMs    = 1500
)

// SpeedTier maps a latency in milliseconds to a symbolic speed tier. Latencies
// of 0 or less (unmeasured) collapse to the "auto" fallback tier.
func SpeedTier(latencyMs int) string {
	switch {
	case latencyMs <= 0:
		return TierAuto
	case latencyMs < latencyUltraFastMs:
		return TierUltraFast
	case latencyMs < latencyFastMs:
		return TierFast
	case latencyMs < latencyMediumMs:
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
	Relays   []RelayHop
	Host     string
	Port     int
	Scheme   string
	Username string
	Password string
	Raw      string // original line / URI, kept for debugging and Clash output
	Source   string // name of the source that produced this raw proxy
	SourceID string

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
	XHTTPOpts   map[string]any    `json:"xhttp_opts,omitempty"`
	Encryption  string            `json:"vless_encryption,omitempty"`
	ALPN        []string          `json:"alpn,omitempty"` // hy2/anytls/trojan alpn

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
const HealthMaxAge = 15 * time.Minute

type Proxy struct {
	AllowedClientIDs     []string          `json:"allowed_client_ids,omitempty"`
	Pinned               bool              `json:"pinned,omitempty"`
	Retained             bool              `json:"retained,omitempty"`
	Asset                AssetMetadata     `json:"asset,omitempty"`
	CheckSkipped         string            `json:"-"`
	Relays               []RelayHop        `json:"relays,omitempty"`
	Scenarios            []ScenarioResult  `json:"scenarios,omitempty"`
	AnonymityValidUntil  time.Time         `json:"anonymity_valid_until,omitempty"`
	Stability            *ProbeStability   `json:"stability"`
	SelectionReliability float64           `json:"-"`
	AnonymityEvidence    string            `json:"anonymity_evidence,omitempty"`
	Observation          *ProbeObservation `json:"observation,omitempty"`
	ID                   string            // stable hash of host:port:scheme
	Host                 string
	Port                 int
	Scheme               string
	Username             string
	Password             string
	Source               string            // name of the source that produced this proxy
	SourceID             string            `json:"source_id,omitempty"`
	Discoveries          []SourceDiscovery `json:"discoveries,omitempty"`
	Country              string            // ISO-3166 alpha-2 code, e.g. "US"
	CountryName          string            // human-readable country name
	Region               string            // derived region (Asia Pacific / Europe / ...)
	HealthExpiresAt      time.Time         `json:"health_expires_at,omitempty"`
	AutoBlacklisted      bool              `json:"auto_blacklisted,omitempty"`
	QuarantinedUntil     time.Time         `json:"quarantined_until,omitempty"`
	ProbeFailureSince    time.Time         `json:"probe_failure_since,omitempty"`
	UserManaged          bool              `json:"user_managed,omitempty"`
	ProbeFailureStreak   int               `json:"probe_failure_streak,omitempty"`
	NextCheckAt          time.Time         `json:"next_check_at,omitempty"`
	Alive                bool
	LatencyMs            int
	SpeedKBps            float64
	Anonymity            string
	LastCheck            time.Time
	LastSeen             time.Time
	CreatedAt            time.Time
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

	// Probe outcomes persist here; forwarding counters live in metrics.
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
	IPQualityType   string
	IPQualityStatus string
	// ASN is the exit IP's Autonomous System number (0 when unknown).
	ASN int
	// ASOrg is the exit IP's AS organization name ("" when unknown).
	ASOrg string

	// --- Node identity / config fingerprint --------------------------------

	// EgressIP is the EXIT IP the proxy actually egresses with, captured by
	// the checker after liveness by tunnelling a GET to an echo endpoint
	// through the node. Empty means the exit IP has not been captured yet
	// (e.g. the node is dead, or no echo endpoint is configured). This is the
	// data basis for same-IP rotation and for the IP-quality scoring that runs
	// on the exit IP rather than the node's host IP. Persisted so the pool
	// survives a restart without re-probing every node.
	EgressIP string `json:"egress_ip,omitempty"`

	// ConfigHash fingerprints scheme, endpoint, credentials and transport.
	// Display names, origins and health do not affect connection identity.
	ConfigHash string `json:"config_hash,omitempty"`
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
	key := strings.ToLower(strings.TrimSpace(host)) + ":" + strconv.Itoa(port) + ":" + scheme
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])
}

// ProxyIdentity includes credentials and transport; plain endpoints keep their legacy IDs.
func ProxyIdentity(p Proxy) string {
	if p.Username == "" && p.Password == "" && p.Transport == nil && len(p.Relays) == 0 {
		return ProxyID(p.Host, p.Port, p.Scheme)
	}
	type identityView struct {
		Relays    []RelayHop `json:"relays,omitempty"`
		Host      string
		Port      int
		Scheme    string
		Username  string
		Password  string
		Transport *Transport
	}
	iv := identityView{
		Relays:    canonicalRelays(p.Relays),
		Host:      strings.ToLower(strings.TrimSpace(p.Host)),
		Port:      p.Port,
		Scheme:    strings.ToLower(strings.TrimSpace(p.Scheme)),
		Username:  p.Username,
		Password:  p.Password,
		Transport: p.Transport,
	}
	data, err := json.Marshal(iv)
	if err != nil {
		data = []byte(iv.Host + ":" + strconv.Itoa(iv.Port) + ":" + iv.Scheme + ":" + iv.Username + ":" + iv.Password)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// LegacyProxyID returns the pre-ProxyIdentity storage key of p: the hash of
// host:port:scheme that ProxyID has always produced. ProxyIdentity reproduces
// this value for a credential-less, transport-less node, so LegacyProxyID !=
// p.ID means the record was written by the older identification rule and may
// still live in the store under this key.
//
// It exists so the fetch/import write paths can adopt those legacy rows — a
// credentialed node stored under the collapsed host:port:scheme key is
// re-keyed to its ProxyIdentity instead of being duplicated on the next fetch.
func LegacyProxyID(p Proxy) string {
	return ProxyID(p.Host, p.Port, p.Scheme)
}

// MigrateLegacyIdentity re-keys p from its legacy host:port:scheme ID to its
// ProxyIdentity. It is a no-op unless the store actually holds a row under the
// legacy key AND that row describes the SAME node (identical ConfigHash), so a
// legacy record belonging to a different config is never hijacked.
//
// The migration is non-destructive: the caller has already persisted p under
// the new key, so a failed delete merely leaves a redundant legacy row to be
// retried on the next fetch rather than losing the node — the same
// save-new-then-delete-old order internal/api/nodes.go uses for renames. A
// missing legacy row is not an error (ErrNotFound is swallowed; the store is
// implementation-agnostic via errors.Is).
//
// Sticky leases, latency samples and in-flight connection counters keyed by the
// old ID are orphaned by the re-key; they are intentionally not migrated here.
func MigrateLegacyIdentity(ctx context.Context, st legacyStore, p Proxy) (bool, error) {
	legacyID := LegacyProxyID(p)
	if legacyID == p.ID {
		return false, nil
	}
	old, err := st.Get(ctx, legacyID)
	if err != nil {
		if errors.Is(err, ErrNotFound) || isNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if ConfigHashOf(old) != ConfigHashOf(p) {
		// The legacy row is a different node (different credentials/transport):
		// leave it alone rather than adopting a stranger's record and its
		// accumulated check state.
		return false, nil
	}
	if err := st.Delete(ctx, legacyID); err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	return true, nil
}

// isNotFound reports whether err carries a not-found error. Store
// implementations may return their own sentinel (store.ErrNotFound) rather than
// this package's; anything whose string ends with "not found" is treated the
// same way, since a legacy row that does not exist is simply "nothing to
// migrate".
func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(err.Error()), "not found")
}

// legacyStore is the minimal store surface MigrateLegacyIdentity needs. The
// concrete store.Store satisfies it; keeping it unexported and local to model
// avoids an import cycle (store imports model).
type legacyStore interface {
	Get(ctx context.Context, id string) (Proxy, error)
	Delete(ctx context.Context, id string) error
}

// ConfigHashOf covers scheme, endpoint, credentials and transport, excluding display and health fields.
func ConfigHashOf(p Proxy) string {
	type configView struct {
		Relays    []RelayHop `json:"relays,omitempty"`
		Scheme    string
		Host      string
		Port      int
		Username  string
		Password  string
		Transport *Transport
	}
	cv := configView{
		Relays:    canonicalRelays(p.Relays),
		Scheme:    strings.ToLower(strings.TrimSpace(p.Scheme)),
		Host:      strings.ToLower(strings.TrimSpace(p.Host)),
		Port:      p.Port,
		Username:  p.Username,
		Password:  p.Password,
		Transport: p.Transport,
	}
	data, err := json.Marshal(cv)
	if err != nil {
		// Defensive: configView is a struct of primitives + a *Transport whose
		// fields are all strings/bools/maps/slices, so json.Marshal cannot fail
		// on it (only chan/func/NaN would, none of which the parser produces).
		// Fall back to a stable-but-unique encoding rather than "" so dedup
		// keeps working if this is ever reached.
		data = []byte(p.Host + ":" + strconv.Itoa(p.Port) + ":" + p.Username + ":" + p.Password)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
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
	if p.CheckBlockReason() != "" {
		return StatusPending
	}
	if p.HealthFresh(time.Now()) {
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
	return p.Host + ":" + strconv.Itoa(p.Port)
}

// Old response-header classifications have no request-side evidence.
func (p Proxy) AnonymityOrUnknown() string {
	if !p.AnonymityValidUntil.IsZero() && !time.Now().Before(p.AnonymityValidUntil) {
		return AnonymityUnknown
	}
	if p.AnonymityEvidence != "request-echo" || p.Anonymity == "" {
		return AnonymityUnknown
	}
	return p.Anonymity
}

func (p Proxy) HealthFresh(now time.Time) bool {
	if !p.Alive || p.LastCheck.IsZero() || p.CheckBlockReason() != "" {
		return false
	}
	until := p.HealthExpiresAt
	if until.IsZero() {
		until = p.LastCheck.Add(HealthMaxAge)
	}
	return now.Before(until) && (p.ExpiresAt.IsZero() || now.Before(p.ExpiresAt))
}

func (p *Proxy) ScheduleNextCheck(interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	p.HealthExpiresAt = p.LastCheck.Add(max(HealthMaxAge, 2*interval))
	delay := interval
	if !p.Alive {
		delay = min(time.Hour, interval*time.Duration(1<<min(max(p.ProbeFailureStreak, 1), 6)))
	}
	p.NextCheckAt = p.LastCheck.Add(delay)
}

func Deduplicate(nodes []Proxy) []Proxy {
	positions := make(map[string]int, len(nodes))
	out := make([]Proxy, 0, len(nodes))
	for _, p := range nodes {
		p.ConfigHash = ConfigHashOf(p)
		if i, ok := positions[p.ConfigHash]; ok {
			if p.LastCheck.After(out[i].LastCheck) {
				p.MergeDiscoveries(out[i])
				out[i] = p
			} else {
				out[i].MergeDiscoveries(p)
			}
			continue
		}
		positions[p.ConfigHash] = len(out)
		out = append(out, p)
	}
	return out
}
