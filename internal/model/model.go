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
	SchemeHTTP   = "http"
	SchemeHTTPS  = "https"
	SchemeSocks5 = "socks5"
	SchemeSocks4 = "socks4"
	SchemeSS     = "ss"
	SchemeVMess  = "vmess"
	SchemeTrojan = "trojan"
)

// --- Anonymity -------------------------------------------------------------

// Anonymity classification produced by the checker based on the response
// headers observed while requesting through the proxy.
const (
	AnonymityTransparent = "transparent" // original IP leaked (X-Forwarded-For == client)
	AnonymityAnonymous    = "anonymous"   // proxy used but IP hidden (Via present, no XFF)
	AnonymityElite        = "elite"       // no proxy headers at all
)

// --- Speed tiers -----------------------------------------------------------

// SpeedTier constants group proxies by measured latency.
const (
	TierUltraFast = "ultrafast" // < 200 ms
	TierFast      = "fast"      // < 500 ms
	TierMedium    = "medium"    // < 1500 ms
	TierSlow      = "slow"      // >= 1500 ms
	TierAuto      = "auto"     // fallback / unknown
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
}

// Proxy is the fully-verified, stored representation of a proxy.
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
	Alive       bool
	LatencyMs   int
	SpeedKBps   float64
	Anonymity   string
	LastCheck   time.Time
	LastSeen    time.Time
	CreatedAt   time.Time
	Raw         string
	Tags        []string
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
