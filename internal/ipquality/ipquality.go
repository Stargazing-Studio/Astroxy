// Package ipquality classifies exit IPs using offline ASN, VPN, Tor and IP2Proxy data.
// Missing evidence stays unknown; the lowest score among matching signals wins.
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
	ip2     *Reader        // may be nil; IP2Proxy BIN (PX1-PX12)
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

// SetIP2 atomically swaps the IP2Proxy BIN reader. Passing nil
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

	q := Quality{Score: 100, Type: TypeUnknown}

	// ASN lookup + datacenter keyword detection.
	if e.asn != nil {
		rec, err := e.asn.ASN(addr.AsSlice())
		if err == nil {
			q.ASN = int(rec.AutonomousSystemNumber)
			q.Org = strings.TrimSpace(rec.AutonomousSystemOrganization)
			if q.ASN != 0 && q.Org != "" {
				q.Type = TypeResidential
			}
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

	if e.ip2 != nil {
		if rec, err := e.ip2.Lookup(ip); err == nil {
			if q.ASN == 0 && rec.ASN != "" {
				q.ASN = safeAtoi(strings.TrimPrefix(rec.ASN, "AS"))
			}
			if q.Org == "" {
				q.Org = rec.ASName
			}
			score, kind := 100, TypeUnknown
			switch strings.ToUpper(rec.ProxyType) {
			case "TOR":
				score, kind = 15, TypeTor
			case "VPN":
				score, kind = 30, TypeVPN
			case "DCH", "SES", "AIC":
				score, kind = 60, TypeDatacenter
			default:
				if rec.IsProxy > 0 {
					score, kind = 50, TypeProxy
				}
			}
			if kind != TypeUnknown && score < q.Score {
				q.Score, q.Type = score, kind
			}
		}
	}
	if q.Type == TypeUnknown {
		q.Score = 0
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
