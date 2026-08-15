// Package ipquality scores an IP's "quality" for proxy use: a 0-100 score and a
// type label (residential / datacenter / vpn / tor / proxy), derived purely
// from OFFLINE databases — no online IP/country service is ever queried.
//
// Four offline signals are combined:
//
//  1. ASN (MaxMind GeoLite2-ASN, an MMDB read with the existing geoip2 reader):
//     the Autonomous System number + organization name. The org name is matched
//     against a keyword set of hosting/cloud providers — a hit means the IP is
//     in a datacenter ASN, not a residential ISP.
//  2. VPN CIDR lists (X4BNet lists_vpn, a plain CIDR text file): an IP inside a
//     listed range is a known VPN exit.
//  3. Tor exit list (check.torproject.org bulk exit list, plain IP text): a
//     listed IP is a Tor exit.
//  4. IP2Location/IP2Proxy BIN (PX11 LITE, read by the in-package ip2location
//     Reader): a dedicated proxy/VPN detection database. It refines the
//     proxy/vpn/tor classification (is_proxy + proxy_type) and backfills ASN/org
//     when the ASN MMDB has no record. Loaded via SetIP2; optional.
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
// Tor exit that also sits in a datacenter ASN is reported as "tor". The
// IP2Location BIN is consulted last and may override the type with its own
// proxy_type when it reports a more specific classification.
//
// The Evaluator is safe for concurrent use; its underlying readers/lists are
// swapped atomically by the updaters (SetASN / SetVPN / SetTor / SetIP2) so a
// refresh never blocks a lookup. With no source loaded it returns a zero-value
// Quality so the checker degrades gracefully.
package ipquality

import (
	"context"
	"io"
	"net/netip"
	"strings"
	"sync"
	"time"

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
//
// The ASN and IP2 readers are swapped atomically via SetASN / SetIP2. The old
// reader is closed after a grace period (deferredCloseDelay) so any Evaluate
// call that already loaded the old pointer finishes before its file handle is
// released. The RWMutex guards the enabled flag and the pointer swaps; Evaluate
// holds the RLock for the full duration of a lookup so a setter cannot swap a
// reader out from under an in-flight query.
type Evaluator struct {
	mu      sync.RWMutex
	asn     *geoip2.Reader // may be nil; ASN MMDB
	vpn     *prefixSet     // may be nil
	tor     *prefixSet     // may be nil
	ip2     *Reader        // may be nil; IP2Location/IP2Proxy BIN (PX11 LITE)
	enabled bool           // false until at least one source loaded
}

// deferredCloseDelay is how long SetASN / SetIP2 wait before closing the old
// reader. It covers any Evaluate call that loaded the old pointer before the
// swap. It is a var so tests can shorten it.
var deferredCloseDelay = 30 * time.Second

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

// SetASN atomically swaps the ASN MMDB reader. Passing nil clears it. The old
// reader is closed after a grace period so any in-flight Evaluate call that
// loaded the old pointer finishes first.
func (e *Evaluator) SetASN(r *geoip2.Reader) {
	e.mu.Lock()
	old := e.asn
	e.asn = r
	e.recomputeEnabled()
	e.mu.Unlock()
	if old != nil {
		deferClose(old)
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

// SetIP2 atomically swaps the IP2Location/IP2Proxy BIN reader. Passing nil
// clears it. The reader is owned by the evaluator (closed on swap after a
// grace period).
func (e *Evaluator) SetIP2(r *Reader) {
	e.mu.Lock()
	old := e.ip2
	e.ip2 = r
	e.recomputeEnabled()
	e.mu.Unlock()
	if old != nil {
		deferClose(old)
	}
}

// recomputeEnabled sets the enabled flag from the currently-loaded sources.
// Caller must hold e.mu.
func (e *Evaluator) recomputeEnabled() {
	e.enabled = e.asn != nil || (e.vpn != nil && e.vpn.len() > 0) || (e.tor != nil && e.tor.len() > 0) || e.ip2 != nil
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

	// IP2Location/IP2Proxy BIN (PX11 LITE) — a dedicated proxy/VPN detection
	// database. When loaded it both refines the proxy/vpn/tor classification
	// (it carries is_proxy + proxy_type) and, when the ASN MMDB is absent or
	// returned no record, fills in ASN/ASName from its own columns. The PX11
	// is_proxy values: 0=not proxy, 1=proxy, 2=SOCKS, 3=HTTPS proxy, 4=Tor,
	// 5=hosting/proxy (datacenter exit). proxy_type labels: VPN/TOR/DCH/PUB/WEB/SES.
	if e.ip2 != nil {
		if rec, err := e.ip2.Lookup(ip); err == nil {
			// Backfill ASN/org from the BIN when the MMDB had nothing.
			if q.ASN == 0 && rec.ASN != "" {
				q.ASN = safeAtoi(strings.TrimPrefix(rec.ASN, "AS"))
				if q.ASN == 0 {
					// Non-numeric ASN: keep 0 but preserve the org text.
					q.ASN = 0
				}
			}
			if q.Org == "" && rec.ASName != "" {
				q.Org = rec.ASName
			}
			switch rec.IsProxy {
			case 4:
				// Tor — most severe.
				q.Score = 15
				q.Type = TypeTor
			case 1, 2, 3:
				// Proxy / SOCKS / HTTPS proxy.
				if q.Score > 50 {
					q.Score = 50
					q.Type = TypeProxy
				}
			case 5:
				// Hosting/datacenter proxy.
				if q.Score > 60 {
					q.Score = 60
					q.Type = TypeDatacenter
				}
			}
			// proxy_type VPN is a strong, specific signal even when is_proxy is 0
			// or 5 (some VPN exits are tagged DCH/hosting rather than is_proxy=1).
			if strings.EqualFold(rec.ProxyType, "VPN") {
				if q.Score > 30 {
					q.Score = 30
					q.Type = TypeVPN
				}
			} else if strings.EqualFold(rec.ProxyType, "TOR") {
				if q.Score > 15 {
					q.Score = 15
					q.Type = TypeTor
				}
			}
		}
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

// deferClose spawns a goroutine that closes c after deferredCloseDelay. This
// gives in-flight Evaluate calls that loaded the old reader time to finish
// before its file handle is released.
func deferClose(c io.Closer) {
	go func() {
		time.Sleep(deferredCloseDelay)
		_ = c.Close()
	}()
}
