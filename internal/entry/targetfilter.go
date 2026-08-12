// This file implements the SSRF target filter for the entry listener: every
// CONNECT / SOCKS5 target is run through isBlockedTarget before any upstream
// dial, so forwarding to the operator's own admin API, cloud metadata
// endpoints, or RFC 1918 / link-local / loopback addresses is denied by
// default. IsBlockedURL / IsPrivateIP are the exported forms used by the
// /api/sub/merge endpoint's SSRF guard. The filter is intentionally
// conservative: when in doubt it refuses.
package entry

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// targetFilterConfig is the per-service policy describing which targets the
// entry listener may tunnel. It is consulted for every CONNECT / SOCKS5 target
// before any upstream dial so SSRF (forwarding to the operator's own admin API,
// cloud metadata endpoints, or other RFC 1918 / link-local addresses) is denied
// by default.
//
// The filter is intentionally conservative: when in doubt it refuses. This is
// the correct trade-off for a proxy entrypoint — a false positive merely
// prompts the operator to set AllowPrivateTargets, while a false negative
// leaks internal services to an untrusted client.
type targetFilterConfig struct {
	// allowPrivate, when true, skips every IP-based block. Reserved for trusted
	// intranet deployments where the entry listener deliberately forwards to
	// private ranges. Defaults to false (filter on).
	allowPrivate bool

	// resolveHost looks up the IP addresses behind a hostname. The default
	// implementation uses net.DefaultResolver; tests inject a stub to avoid
	// real DNS. Resolved IPs are checked the same way as literals so a domain
	// that points at an internal address is rejected — though see the DNS
	// rebinding caveat on isBlockedTarget.
	resolveHost func(ctx context.Context, host string) ([]net.IP, error)
}

// defaultResolveHost resolves a hostname to its A/AAAA records via the
// standard library resolver. An IP literal is returned as-is.
func defaultResolveHost(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

// isBlockedTarget reports whether host (a literal IP or a domain) should be
// refused by the entry listener. A target is blocked when ANY of the addresses
// it resolves to is in a private / reserved range — so a domain that returns a
// public AND a private record is still refused (defensive: a public lookup that
// also yields an internal address is almost always misconfiguration or an
// attacker probing internal ranges).
//
// DNS rebinding limitation: an attacker controlling the authoritative resolver
// for a domain can return a public IP here (passing the check) and then, by
// the time the upstream proxy re-resolves it, flip it to an internal address.
// Fully defeating this would require pinning the resolved IP for the lifetime
// of the connection and forcing the upstream dial to use that exact IP rather
// than re-resolving the domain — which the proxydial layer does not support
// across all protocols. The check here raises the bar (it stops naive SSRF and
// direct-IP probes) and is the pragmatic defence; full rebinding protection is
// out of scope for the entry layer alone.
func (c targetFilterConfig) isBlockedTarget(ctx context.Context, host string) (bool, error) {
	if c.allowPrivate {
		return false, nil
	}
	resolve := c.resolveHost
	if resolve == nil {
		resolve = defaultResolveHost
	}
	ips, err := resolve(ctx, host)
	if err != nil {
		// Resolution failure is treated as blocked: we cannot prove the target
		// is safe, so refuse rather than tunnel to an unknown address. The
		// error is surfaced so the client sees a meaningful rejection rather
		// than a silent drop.
		return true, fmt.Errorf("entry: resolve target %q: %w", host, err)
	}
	for _, ip := range ips {
		if isPrivateIP(ip) {
			return true, nil
		}
	}
	return false, nil
}

// isPrivateIP reports whether ip is in a private, loopback, link-local,
// multicast, or otherwise reserved range that the entry listener must not
// tunnel to. The full list (mirroring the SSRF checklist on the task):
//
//   - IPv4 loopback 127.0.0.0/8
//   - IPv4 private 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16
//   - IPv4 CGNAT 100.64.0.0/10
//   - IPv4 link-local 169.254.0.0/16 (includes cloud metadata 169.254.169.254)
//   - IPv4 multicast 224.0.0.0/4
//   - IPv4 reserved 0.0.0.0/8
//   - IPv6 loopback ::1
//   - IPv6 unique-local fc00::/7
//   - IPv6 link-local fe80::/10
//   - IPv6 multicast ff00::/8
//   - IPv6 unspecified ::
//
// Unspecified (0.0.0.0 / ::) is also rejected because dialing it is invalid and
// historically a proxy accepting it has been used to reflect traffic.
func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// Normalize so IPv4-in-IPv6 wrappers compare correctly against the v4
	// ranges below; the v6 ranges are checked on the 16-byte form.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, cidr := range blockedV4CIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	for _, cidr := range blockedV6CIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	if ip.IsUnspecified() {
		return true
	}
	return false
}

// blockedV4CIDRs are the IPv4 ranges the entry listener refuses to tunnel to.
// Parsed once at init; Contains is a mask compare so this is cheap per target.
var blockedV4CIDRs = mustParseCIDRs([]string{
	"0.0.0.0/8",       // reserved ("this network")
	"10.0.0.0/8",      // RFC 1918 private
	"100.64.0.0/10",   // CGNAT (RFC 6598)
	"127.0.0.0/8",     // loopback
	"169.254.0.0/16",  // link-local incl. cloud metadata 169.254.169.254
	"172.16.0.0/12",   // RFC 1918 private
	"192.0.0.0/24",    // IETF protocol assignments (DIR)
	"192.0.2.0/24",    // TEST-NET-1 (documentation)
	"192.168.0.0/16",  // RFC 1918 private
	"198.18.0.0/15",   // benchmarking (RFC 2544)
	"198.51.100.0/24", // TEST-NET-2 (documentation)
	"203.0.113.0/24",  // TEST-NET-3 (documentation)
	"224.0.0.0/4",     // multicast
	"240.0.0.0/4",     // reserved (class E + 255.255.255.255 broadcast)
})

// blockedV6CIDRs are the IPv6 ranges the entry listener refuses to tunnel to.
var blockedV6CIDRs = mustParseCIDRs([]string{
	"::1/128",       // loopback
	"::/128",        // unspecified
	"fc00::/7",      // unique local address
	"fe80::/10",     // link-local
	"ff00::/8",      // multicast
	"2001:db8::/32", // documentation
})

// mustParseCIDRs parses a list of CIDR strings into *net.IPNet. It panics on a
// malformed entry — these are compile-time constants, so a bad entry is a
// programmer error and should fail loud at init, not at runtime.
func mustParseCIDRs(cidrs []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(fmt.Sprintf("entry: bad blocked CIDR %q: %v", c, err))
		}
		out = append(out, n)
	}
	return out
}

// IsPrivateIP is the exported form of isPrivateIP for callers outside the entry
// package (notably the /api/sub/merge endpoint's SSRF guard). It reports whether
// ip is in a private, loopback, link-local, multicast, or otherwise reserved
// range — the same checklist isPrivateIP applies to entry-listener targets.
func IsPrivateIP(ip net.IP) bool { return isPrivateIP(ip) }

// IsBlockedURL validates rawURL for outbound fetching (SSRF defence for the
// subscription merge endpoint). It accepts http/https only, rejects file:// and
// other non-HTTP schemes, parses the host, and refuses any host that resolves to
// a private/reserved IP — including loopback (127.0.0.0/8, ::1).
//
// Loopback is deliberately rejected here even though a local subconverter is a
// legitimate target: the /api/sub/merge endpoint is PUBLIC (same gate as
// /api/sub), so anyone who can reach the API can drive it. Allowing loopback
// fetches would let an unauthenticated remote attacker probe the operator's
// loopback services (admin panels, cloud-metadata-via-localhost-redirects,
// internal APIs bound to 127.0.0.1). An operator who genuinely needs to merge a
// local subscription should run that subscription through the normal source
// pipeline (which does its own fetching at config load, behind the authed
// config API) rather than through the public merge endpoint.
//
// A hostname (not an IP literal) is resolved via the standard library resolver;
// resolution failure is treated as blocked because we cannot prove the target is
// safe. The DNS-rebinding caveat documented on isBlockedTarget applies here too —
// this guards against naive SSRF and direct intranet-IP probes, not a fully
// adversarial resolver.
//
// This is intentionally a pure validation function with no side effects on the
// request context; callers pass the resulting error to the user unchanged.
func IsBlockedURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("entry: parse url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("entry: scheme %q not allowed (http/https only)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("entry: url has no host")
	}
	// IP literal: check directly. Hostname: resolve and check each record. A
	// domain that returns a private record is refused (defensive — see the
	// isBlockedTarget comment).
	ips, err := defaultResolveHost(context.Background(), host)
	if err != nil {
		return fmt.Errorf("entry: resolve %q: %w", host, err)
	}
	for _, ip := range ips {
		if isPrivateIP(ip) {
			return fmt.Errorf("entry: host %s resolves to private/reserved IP %s", host, ip)
		}
	}
	return nil
}
