// Package ipquality scores an IP's "quality" for proxy use: a 0-100 score and a
// type label (residential / datacenter / vpn / tor / proxy), derived purely
// from OFFLINE databases — no online IP/country service is ever queried.
//
// Three offline signals are combined:
//
//  1. ASN (MaxMind GeoLite2-ASN, an MMDB read with the existing geoip2 reader):
//     the Autonomous System number + organization name. The org name is matched
//     against a keyword set of hosting/cloud providers — a hit means the IP is
//     in a datacenter ASN, not a residential ISP.
//  2. VPN CIDR lists (X4BNet lists_vpn, a plain CIDR text file): an IP inside a
//     listed range is a known VPN exit.
//  3. Tor exit list (check.torproject.org bulk exit list, plain IP text): a
//     listed IP is a Tor exit.
//
// Scoring (penalties subtracted from a residential baseline of 100):
//
//	datacenter ASN   → type "datacenter", score 60
//	anonymous proxy  → type "proxy",     score 50  (from anonymity heuristics)
//	VPN CIDR hit     → type "vpn",       score 30
//	Tor exit hit     → type "tor",       score 15
//	otherwise        → type "residential", score 100
//
// When multiple signals match, the most severe (lowest-score) type wins so a
// Tor exit that also sits in a datacenter ASN is reported as "tor".
//
// The Evaluator is safe for concurrent use; its underlying readers/lists are
// swapped atomically by the updaters so a refresh never blocks a lookup.
package ipquality

import (
	"context"
	"net/netip"
	"strings"
	"sync"

	"github.com/oschwald/geoip2-golang"
)

// Type labels for the quality classification.
const (
	TypeResidential = "residential"
	TypeDatacenter  = "datacenter"
	TypeVPN         = "vpn"
	TypeTor         = "tor"
	TypeProxy       = "proxy"
	TypeUnknown     = "unknown"
)

// Quality is the outcome of an IP quality evaluation.
type Quality struct {
	Score int    // 0-100, higher is "better" (residential) for proxy diversity
	Type  string // one of the Type* constants
	ASN   int    // Autonomous System number, 0 when unknown
	Org   string // AS organization name, "" when unknown
}

// Evaluator combines an ASN MMDB reader + CIDR/IP list sets to score an IP. A
// nil Evaluator (or one with no sources loaded) returns a zero-value Quality so
// the checker degrades gracefully when IP-quality DBs are unavailable.
type Evaluator struct {
	mu      sync.RWMutex
	asn     *geoip2.Reader // may be nil; ASN MMDB
	vpn     *prefixSet     // may be nil
	tor     *prefixSet     // may be nil
	enabled bool           // false until at least one source loaded
}

// New returns an empty Evaluator. Sources are loaded via SetASN / SetVPN / SetTor
// by the updaters; until then Evaluate returns {Score:0, Type:Unknown}.
func New() *Evaluator {
	return &Evaluator{}
}

// Enabled reports whether any IP-quality source has been loaded.
func (e *Evaluator) Enabled() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.enabled
}

// SetASN atomically swaps the ASN MMDB reader. Passing nil clears it.
func (e *Evaluator) SetASN(r *geoip2.Reader) {
	e.mu.Lock()
	old := e.asn
	e.asn = r
	e.recomputeEnabled()
	e.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// SetVPN atomically swaps the VPN CIDR set. Passing nil clears it.
func (e *Evaluator) SetVPN(s *prefixSet) {
	e.mu.Lock()
	e.vpn = s
	e.recomputeEnabled()
	e.mu.Unlock()
}

// SetTor atomically swaps the Tor exit set. Passing nil clears it.
func (e *Evaluator) SetTor(s *prefixSet) {
	e.mu.Lock()
	e.tor = s
	e.recomputeEnabled()
	e.mu.Unlock()
}

// recomputeEnabled sets the enabled flag from the currently-loaded sources.
// Caller must hold e.mu.
func (e *Evaluator) recomputeEnabled() {
	e.enabled = e.asn != nil || (e.vpn != nil && e.vpn.len() > 0) || (e.tor != nil && e.tor.len() > 0)
}

// Evaluate scores ip. With no sources loaded it returns {Score:0, Type:Unknown}
// so the caller can choose to skip persisting a meaningless 0. The ip MUST be a
// parsed literal; hostnames must be resolved upstream.
func (e *Evaluator) Evaluate(_ context.Context, ip string) Quality {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.enabled {
		return Quality{Score: 0, Type: TypeUnknown}
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return Quality{Score: 0, Type: TypeUnknown}
	}

	q := Quality{Score: 100, Type: TypeResidential}

	// ASN lookup + datacenter keyword detection.
	if e.asn != nil {
		rec, err := e.asn.ASN(addr.AsSlice())
		if err == nil {
			q.ASN = int(rec.AutonomousSystemNumber)
			q.Org = strings.TrimSpace(rec.AutonomousSystemOrganization)
			if isDatacenterASN(q.Org) {
				q.Score = 60
				q.Type = TypeDatacenter
			}
		}
	}

	// VPN CIDR hit overrides datacenter (VPN exits are the more specific signal).
	if e.vpn != nil && e.vpn.contains(addr) {
		q.Score = 30
		q.Type = TypeVPN
	}
	// Tor exit hit overrides VPN (Tor is the most severe).
	if e.tor != nil && e.tor.contains(addr) {
		q.Score = 15
		q.Type = TypeTor
	}
	return q
}

// isDatacenterASN reports whether the AS organization name matches a hosting /
// cloud / datacenter provider keyword. Residential ISPs (Comcast, Deutsche
// Telekom, China Telecom, …) don't carry these keywords, so this is a high-
// precision signal for "this IP lives in a server rack, not a home".
func isDatacenterASN(org string) bool {
	if org == "" {
		return false
	}
	o := strings.ToLower(org)
	for _, kw := range datacenterKeywords {
		if strings.Contains(o, kw) {
			return true
		}
	}
	return false
}

// datacenterKeywords is the matched-substring set of hosting/cloud/datacenter
// provider names found in AS organization strings. Curated from the common
// MaxMind GeoLite2-ASN org names for major hosting providers; intentionally
// broad — a false positive (residential IP flagged datacenter) only lowers the
// score to 60, which is conservative, not destructive.
var datacenterKeywords = []string{
	"hosting", "datacenter", "data center", "cloud", "server",
	"ovh", "hetzner", "digitalocean", "amazon", "aws", "google", "microsoft",
	"azure", "vultr", "linode", "contabo", "leaseweb", "allocat", "leasing",
	"m247", "choopa", "constant", "gcore", "selectel", "scaleway",
	"online s.a.s", "iliad", "colocation", "colocating", "vps", "dedicated",
	"as-choopa", "datacamp", "udch", "mexico datacenter", "host",
}
