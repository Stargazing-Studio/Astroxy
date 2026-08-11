package ipquality

import (
	"bufio"
	"io"
	"net/netip"
	"sort"
	"strings"
)

// prefixSet is an in-memory set of IP/CIDR prefixes loaded from a plain-text
// list (one IP or CIDR per line). Contains is a linear scan over a sorted,
// de-duplicated slice — the VPN list is ~7k entries and the Tor exit list is
// ~2k, so at the checker's concurrency (~100 alive IPs per run) a full run is
// well under a million O(1) netip.Prefix.Contains calls: a few milliseconds.
//
// Lines may carry a trailing comment after '#' or whitespace; blank/comment
// lines are ignored. Both bare IPs ("1.2.3.4") and CIDRs ("10.0.0.0/8") are
// accepted; a bare IP is stored as a /32 (v4) or /128 (v6) prefix.
type prefixSet struct {
	prefixes []netip.Prefix
}

// parsePrefixSet reads a text body of IP/CIDR lines into a prefixSet, ignoring
// blank and comment lines. Invalid lines are skipped (a partial list is still
// usable). Entries are de-duplicated and sorted for cache-friendly iteration.
func parsePrefixSet(r io.Reader) *prefixSet {
	var seen = make(map[netip.Prefix]struct{})
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024) // long CIDR/IPv6 lines
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.IndexAny(line, "# \t"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pfx, err := parseLinePrefix(line)
		if err != nil {
			continue
		}
		seen[pfx] = struct{}{}
	}
	out := make([]netip.Prefix, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Addr().Less(out[j].Addr())
	})
	return &prefixSet{prefixes: out}
}

// parseLinePrefix parses a single IP or CIDR line into a Prefix. A bare IP
// becomes a single-host prefix (/32 v4, /128 v6).
func parseLinePrefix(line string) (netip.Prefix, error) {
	if strings.Contains(line, "/") {
		return netip.ParsePrefix(line)
	}
	addr, err := netip.ParseAddr(line)
	if err != nil {
		return netip.Prefix{}, err
	}
	return addr.Prefix(addr.BitLen())
}

// contains reports whether any prefix in the set covers addr.
func (s *prefixSet) contains(addr netip.Addr) bool {
	if s == nil {
		return false
	}
	for _, p := range s.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// len returns the number of prefixes in the set.
func (s *prefixSet) len() int {
	if s == nil {
		return 0
	}
	return len(s.prefixes)
}
