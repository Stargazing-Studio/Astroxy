package latency

import (
	"strings"
)

// secondLevelSuffixes is the built-in set of common two-level eTLDs (a second
// label under a top-level suffix) used by [eTLDPlus1]. When a host ends with
// one of these, the last three labels are returned as the eTLD+1; otherwise
// the last two are returned.
//
// This is a deliberate simplification: the production-grade alternative is
// golang.org/x/net/publicsuffix, which would add a (large) non-stdlib
// dependency. The set below covers the suffixes that appear most often in
// real proxy traffic; unknown ones degrade to last-two-labels, which is
// still a usable aggregation key (it just over-aggregates slightly for the
// rare affected country TLD).
var secondLevelSuffixes = map[string]struct{}{
	// Common commercial / co- variants.
	"co.uk":  {},
	"co.jp":  {},
	"co.kr":  {},
	"co.nz":  {},
	"co.in":  {},
	"co.za":  {},
	"com.cn": {},
	"com.hk": {},
	"com.au": {},
	"com.tw": {},
	"com.sg": {},
	"com.my": {},
	"com.br": {},
	"com.mx": {},
	"com.ar": {},
	"com.tr": {},
	"com.ua": {},
	"com.ph": {},
	"com.vn": {},
	"com.co": {},
	"com.pe": {},
	"com.eg": {},
	"com.ng": {},
	"com.pk": {},
	"com.bd": {},
	// Government / academic / net / org second-level suffixes.
	"gov.uk": {},
	"gov.cn": {},
	"gov.au": {},
	"gov.hk": {},
	"gov.br": {},
	"ac.uk":  {},
	"ac.jp":  {},
	"ac.kr":  {},
	"ac.cn":  {},
	"edu.cn": {},
	"edu.au": {},
	"edu.hk": {},
	"edu.tw": {},
	"edu.sg": {},
	"net.cn": {},
	"net.au": {},
	"net.nz": {},
	"net.uk": {},
	"org.cn": {},
	"org.au": {},
	"org.uk": {},
	"ne.jp":  {},
	"or.jp":  {},
	"or.kr":  {},
}

// eTLDPlus1 returns the eTLD+1 (registrable domain) of host, used as the
// aggregation key in [Table].
//
// Rules, applied in order:
//
//  1. An empty host stays empty.
//  2. Bracketed IPv6 literals ([::1]) are returned verbatim.
//  3. If the host is an IPv4 dotted-quad (four numeric labels), return it
//     verbatim — IPs are not domain names and must not be aggregated.
//  4. A single-label host (e.g. "localhost") is returned verbatim.
//  5. If the last two labels form a known [secondLevelSuffixes] entry, return
//     the last three labels.
//  6. Otherwise return the last two labels.
//
// The function is lowercase-only and does no validation; callers may pass a
// hostname from net/url, an HTTP Host header, or a CONNECT target.
func eTLDPlus1(host string) string {
	if host == "" {
		return ""
	}
	// Strip an optional port: "example.com:80" → "example.com". A trailing
	// port only appears when callers forget to strip it; we tolerate it.
	if i := strings.LastIndexByte(host, ':'); i >= 0 && strings.Count(host, ":") == 1 {
		host = host[:i]
	}
	// Strip an optional trailing dot (FQDN root).
	host = strings.TrimSuffix(host, ".")
	host = strings.ToLower(host)

	// Bracketed IPv6 literal.
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host
	}

	labels := strings.Split(host, ".")
	// IPv4 dotted-quad: four labels, all numeric.
	if len(labels) == 4 && isNumericLabels(labels) {
		return host
	}
	if len(labels) <= 2 {
		return host
	}

	// Check whether the last two labels form a known two-level suffix.
	lastTwo := labels[len(labels)-2] + "." + labels[len(labels)-1]
	if _, ok := secondLevelSuffixes[lastTwo]; ok {
		// e.g. a.b.example.co.uk → example.co.uk (last three labels).
		return strings.Join(labels[len(labels)-3:], ".")
	}
	// Default: last two labels (e.g. www.example.com → example.com).
	return strings.Join(labels[len(labels)-2:], ".")
}

// isNumericLabels reports whether every label in s parses as an IPv4 octet:
// 1-3 digits, no leading zero (except "0" itself), value in [0,255].
func isNumericLabels(s []string) bool {
	for _, label := range s {
		if len(label) == 0 || len(label) > 3 {
			return false
		}
		if len(label) > 1 && label[0] == '0' {
			return false
		}
		var v int
		for _, c := range label {
			if c < '0' || c > '9' {
				return false
			}
			v = v*10 + int(c-'0')
		}
		if v > 255 {
			return false
		}
	}
	return true
}
