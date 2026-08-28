package api

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
)

var (
	errSubTokenNotConfigured = errors.New("subscription token not configured")
	errSubTokenRequired      = errors.New("subscription token required")
)

// maxMergeURLs caps the number of external subscription URLs the merge endpoint
// will fetch in a single request, bounding amplification and fetch time.
const maxMergeURLs = 10

// handleGroups returns the country×tier matrix, or by=region|tier aggregates.
func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	by := r.URL.Query().Get("by")
	switch by {
	case "region":
		out := make([]map[string]any, 0)
		counts := map[string]int{}
		healthy := map[string]int{}
		for _, region := range geo.Regions {
			counts[region] = 0
			healthy[region] = 0
		}
		for _, p := range ps {
			region := p.Region
			if region == "" {
				region = geo.RegionOf(p.Country)
			}
			counts[region]++
			if p.Alive {
				healthy[region]++
			}
		}
		for _, region := range geo.Regions {
			out = append(out, map[string]any{"region": region, "count": counts[region], "healthy": healthy[region]})
		}
		writeJSON(w, http.StatusOK, out)
	case "tier":
		out := make([]map[string]any, 0)
		counts := map[string]int{}
		for _, p := range ps {
			counts[model.SpeedTier(p.LatencyMs)]++
		}
		for _, t := range []string{model.TierUltraFast, model.TierFast, model.TierMedium, model.TierSlow, model.TierAuto} {
			out = append(out, map[string]any{"tier": t, "count": counts[t]})
		}
		writeJSON(w, http.StatusOK, out)
	default: // country (×tier matrix)
		type key struct{ country, tier string }
		counts := map[key]int{}
		for _, p := range ps {
			c := p.Country
			if c == "" {
				c = "unknown"
			}
			counts[key{c, model.SpeedTier(p.LatencyMs)}]++
		}
		keys := make([]key, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].country != keys[j].country {
				return keys[i].country < keys[j].country
			}
			return keys[i].tier < keys[j].tier
		})
		out := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			out = append(out, map[string]any{"country": k.country, "countryCode": k.country, "tier": k.tier, "count": counts[k]})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// handleSub returns the subscription in clash, v2ray (base64), plain, or one of
// the iOS/macOS-native formats (surge / quantumult / loon). Query params:
//
//	format=clash|v2ray|plain|surge|quantumult|loon  (default clash)
//	alive=true|false          (default true; set false to include dead nodes)
//	country=US                (filter by country code)
//	tier=fast                 (filter by speed tier)
//	group=country-US|tier-fast (filter by generated group label)
//	limit=100                 (cap the node count; lowest-latency first)
//	sort=latency|quality|country  (ordering before the limit is applied)
func (s *Server) handleSub(w http.ResponseWriter, r *http.Request) {
	// Token gate (fail-closed). When subToken is configured, the request must
	// carry ?token=<subToken> (or the X-Sub-Token header). When subToken is
	// NOT configured the endpoint refuses to serve — a public, unauthenticated
	// subscription would leak the full node pool to anyone who can reach the
	// API. Operators who want the public behavior must explicitly set a token
	// and distribute it (or a subscription URL embedding it). This matches the
	// /api/sub/merge gate below.
	if s.subToken == "" {
		writeError(w, http.StatusUnauthorized, errSubTokenNotConfigured)
		return
	}
	if !subTokenMatches(r, s.subToken) {
		writeError(w, http.StatusUnauthorized, errSubTokenRequired)
		return
	}
	f := store.Filter{Alive: boolPtr(true)}
	if a := r.URL.Query().Get("alive"); a == "false" {
		f.Alive = nil
	}
	country := r.URL.Query().Get("country")
	tier := r.URL.Query().Get("tier")
	group := r.URL.Query().Get("group")
	if country != "" {
		f.Country = country
	}
	// Extra dimensions surfaced for the subscription endpoint so a client can
	// pull a protocol/quality/source slice without post-filtering. protocol
	// maps to the model scheme via the same helper /api/nodes uses; status /
	// source / enabled / anonymity pass straight through to store.Filter.
	if proto := r.URL.Query().Get("protocol"); proto != "" {
		f.Scheme = schemeFromProtocol(proto)
	}
	if status := r.URL.Query().Get("status"); status != "" {
		f.Status = status
	}
	if src := r.URL.Query().Get("source"); src != "" {
		f.Source = src
	}
	if e := r.URL.Query().Get("enabled"); e != "" {
		if b, err := parseBool(e); err == nil {
			f.Enabled = &b
		}
	}
	if anon := r.URL.Query().Get("anonymity"); anon != "" {
		f.Anonymity = anon
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "clash"
	}

	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if group != "" {
		ps = filterByGroup(ps, group)
	}
	if tier != "" {
		ps = filterByTier(ps, tier)
	}

	// Order the node set before applying the limit so the subscription keeps the
	// best nodes when a client caps the count. Default: lowest latency first.
	sortProxies(ps, r.URL.Query().Get("sort"))
	if limit, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && limit > 0 && limit < len(ps) {
		ps = ps[:limit]
	}

	switch format {
	case "clash":
		opts := s.clashOpts
		opts.Name = "Astroxy"
		out, err := clash.Generate(ps, opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("content-type", "text/yaml; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy.yaml"`)
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "v2ray":
		// base64-encoded list of v2ray share-link URIs (one per line). This is the
		// format Nekobox / v2rayN fetch as a single subscription blob.
		out := sub.V2Base64(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy.txt"`)
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "plain":
		// Plaintext share-link URIs (NOT base64-encoded), one per line. Each URI
		// carries the full transport (sni/alpn/reality/obfs/...) so a v2ray client
		// consuming the plain list reconstructs the node exactly.
		out := sub.Plain(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-plain.txt"`)
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "surge":
		// Surge subscription: a [Proxy] section with one line per supported node
		// (ss/vmess/trojan/http/https/socks5). Unsupported protocols are skipped.
		// This is a basic implementation: it emits the node list under [Proxy] and
		// does not synthesize [General]/[Policy] strategy sections.
		out := sub.Surge(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-surge.conf"`)
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "quantumult":
		// QuantumultX subscription: a [server_local] section with one line per
		// supported node (ss/vmess/trojan/http/https/socks5/anytls). Unsupported
		// protocols (vless/hysteria2/tuic) are skipped.
		out := sub.Quantumult(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-quantumult.conf"`)
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "loon":
		// Loon subscription: a [Proxy] section with one line per supported node
		// (ss/vmess/trojan/http/https/socks5/hysteria2/anytls). Unsupported
		// protocols (vless/tuic) are skipped.
		out := sub.Loon(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-loon.conf"`)
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	default:
		writeError(w, http.StatusBadRequest, unknownFormatErr(format))
	}
}

// handleSubMeta returns subscription metadata for the Subscriptions page: the
// three format URLs plus the real group counts (country×tier matrix + ALL) so
// the UI can show live node distribution instead of placeholder zeros.
func (s *Server) handleSubMeta(w http.ResponseWriter, r *http.Request) {
	base := basePath(r)
	ps, _ := s.store.List(r.Context(), store.Filter{Alive: boolPtr(true)})
	total := len(ps)

	// Country groups (sorted by count desc, then name) with live counts.
	type grp struct {
		name, gtype string
		count       int
	}
	byCountry := map[string]int{}
	for _, p := range ps {
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		byCountry[c]++
	}
	byTier := map[string]int{}
	for _, p := range ps {
		byTier[model.SpeedTier(p.LatencyMs)]++
	}

	groups := make([]map[string]any, 0, 2+len(byCountry)+len(byTier))
	groups = append(groups, map[string]any{"name": "ALL", "type": "select", "count": total})
	groups = append(groups, map[string]any{"name": "by-country", "type": "select", "count": len(byCountry)})
	groups = append(groups, map[string]any{"name": "by-tier", "type": "url-test", "count": len(byTier)})
	// Per-country select groups, sorted by count desc then name for a useful UI.
	cs := make([]grp, 0, len(byCountry))
	for c, n := range byCountry {
		cs = append(cs, grp{"country-" + c, "select", n})
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].count != cs[j].count {
			return cs[i].count > cs[j].count
		}
		return cs[i].name < cs[j].name
	})
	for _, g := range cs {
		groups = append(groups, map[string]any{"name": g.name, "type": g.gtype, "count": g.count})
	}
	// Per-tier url-test groups.
	for _, t := range []string{model.TierUltraFast, model.TierFast, model.TierMedium, model.TierSlow, model.TierAuto} {
		if n, ok := byTier[t]; ok {
			groups = append(groups, map[string]any{"name": "tier-" + t, "type": "url-test", "count": n})
		}
	}

	// By-protocol counts for the UI's "what's in this sub" breakdown.
	byScheme := map[string]int{}
	for _, p := range ps {
		byScheme[p.Scheme]++
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"clashUrl":      base + "/api/sub?format=clash",
		"v2rayUrl":      base + "/api/sub?format=v2ray",
		"plainUrl":      base + "/api/sub?format=plain",
		"surgeUrl":      base + "/api/sub?format=surge",
		"quantumultUrl": base + "/api/sub?format=quantumult",
		"loonUrl":       base + "/api/sub?format=loon",
		// subToken is echoed back so the logged-in Subscriptions page can build
		// copy-ready URLs that already carry ?token=... without the operator having
		// to type it. The route /api/sub/meta is PUBLIC (registered before the auth
		// group, like /api/sub), so authMiddleware has NOT populated the context and
		// reaching this handler proves nothing about the caller. Re-resolve the
		// session here: only echo subToken when the caller presents a valid admin
		// session (bearer token → session cookie → ?token= query). Anonymous
		// callers get an empty subToken and must already know it to reach /api/sub.
		// Dev mode (s.auth == nil) echoes s.subToken for local operator
		// convenience since there is no auth surface to protect.
		"subToken": s.echoSubToken(r),
		"groups":   groups,
		"stats": map[string]any{
			"total":     total,
			"byCountry": byCountry,
			"byTier":    byTier,
			"byScheme":  byScheme,
		},
	})
}

// echoSubToken returns s.subToken only when the caller of the public
// /api/sub/meta route presents a valid admin session. The route is public
// (registered before the auth group), so the context does not carry a role and
// we must re-resolve the session here. A viewer/operator session yields "" so a
// lesser-privileged caller cannot harvest the sub token via /api/sub/meta. In
// dev mode (s.auth == nil) the full s.subToken is returned because there is no
// auth surface to protect.
func (s *Server) echoSubToken(r *http.Request) string {
	if s.auth == nil {
		return s.subToken
	}
	tok := bearerToken(r)
	if tok == "" {
		if c, err := r.Cookie("session"); err == nil {
			tok = c.Value
		}
	}
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	if tok == "" || !s.auth.Validate(tok) {
		return ""
	}
	info, ok := s.auth.SessionFor(tok)
	if !ok {
		return ""
	}
	// info.Role == "" is the legacy password-only bootstrap-admin token (no
	// identity carried), which roleFromContext treats as admin elsewhere —
	// echo the subToken for it too.
	if info.Role == "" || info.Role == string(store.RoleAdmin) {
		return s.subToken
	}
	return ""
}


// "latency" = lowest-latency first (best subscription quality); "quality" =
// highest IP-quality score first; "country" = alphabetical by country then
// latency. An empty/unknown key falls back to latency.
func sortProxies(ps []model.Proxy, key string) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "quality":
		sort.SliceStable(ps, func(i, j int) bool {
			if ps[i].IPQualityScore != ps[j].IPQualityScore {
				return ps[i].IPQualityScore > ps[j].IPQualityScore
			}
			return ps[i].LatencyMs < ps[j].LatencyMs
		})
	case "country":
		sort.SliceStable(ps, func(i, j int) bool {
			if ps[i].Country != ps[j].Country {
				return ps[i].Country < ps[j].Country
			}
			return ps[i].LatencyMs < ps[j].LatencyMs
		})
	default: // latency
		sort.SliceStable(ps, func(i, j int) bool {
			// Nodes with no measured latency sink to the bottom; among measured
			// ones the lowest latency wins so the subscription leads with the
			// fastest nodes.
			li, lj := ps[i].LatencyMs, ps[j].LatencyMs
			if li == 0 {
				li = 1 << 30
			}
			if lj == 0 {
				lj = 1 << 30
			}
			return li < lj
		})
	}
}

// subUserInfo builds the Clash "subscription-userinfo" header: upload/download
// totals + expiry, the convention Clash/Mihomo use to show traffic remaining.
// We report cumulative forwarded bytes across the subscription's nodes; no
// expiry is enforced (0), so clients display "unlimited".
func subUserInfo(ps []model.Proxy) string {
	var up, down uint64
	for _, p := range ps {
		up += p.UploadTotal
		down += p.DownloadTotal
	}
	return fmt.Sprintf("upload=%d; download=%d; total=%d; expire=0", up, down, up+down)
}

// base64UTF8 returns base64(standard) of s, used for the profile-title header
// (Clash expects a base64-encoded UTF-8 title so non-ASCII names render right).
func base64UTF8(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// basePath returns the scheme+host of the request.
func basePath(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// filterByGroup narrows the proxy list to a single group label. A group label
// is one of "country-<cc>", "tier-<tier>", or "protocol-<scheme>": the prefix
// selects which proxy field is matched, and the suffix is compared
// case-insensitively. Unknown prefixes (no matching field) match nothing so a
// typo in a group name degrades to an empty group rather than leaking the
// entire unfiltered list.
func filterByGroup(ps []model.Proxy, group string) []model.Proxy {
	var out []model.Proxy
	target := strings.TrimPrefix(group, "country-")
	target = strings.TrimPrefix(target, "tier-")
	// D1: also handle the protocol- prefix, matching p.Scheme (the on-the-wire
	// protocol) case-insensitively. TrimPrefix is safe to chain because the
	// earlier trims only strip their own prefix (a label cannot start with two
	// different prefixes at once).
	isProtocolGroup := strings.HasPrefix(group, "protocol-")
	target = strings.TrimPrefix(target, "protocol-")
	for _, p := range ps {
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		if strings.EqualFold(c, target) || model.SpeedTier(p.LatencyMs) == target {
			out = append(out, p)
			continue
		}
		if isProtocolGroup && strings.EqualFold(p.Scheme, target) {
			out = append(out, p)
		}
	}
	return out
}

// filterByTier narrows the list to a speed tier.
func filterByTier(ps []model.Proxy, tier string) []model.Proxy {
	var out []model.Proxy
	for _, p := range ps {
		if model.SpeedTier(p.LatencyMs) == tier {
			out = append(out, p)
		}
	}
	return out
}

// knownFormats is the allowlist of subscription formats every sub/distribute
// endpoint accepts. It is the single source of truth so /api/sub,
// /api/sub/merge, and /api/distribute never disagree on what is renderable.
var knownFormats = map[string]bool{
	"clash":     true,
	"v2ray":     true,
	"plain":     true,
	"surge":     true,
	"quantumult": true,
	"loon":      true,
}

// isKnownFormat reports whether f is a renderable subscription format. Empty
// is NOT known (callers default clash before calling, but the guard makes the
// intent explicit for gate checks).
func isKnownFormat(f string) bool { return knownFormats[f] }

// handleSubMerge is the subconverter core: it fetches one or more external
// subscription URLs (?url= repeated), parses each to RawProxy, converts to
// model.Proxy WITHOUT a liveness test (external subscriptions are assumed
// pre-verified — the caller vouched for them by subscribing), merges them with
// the local pool's alive nodes, dedups by host:port (keeping the highest-priority
// scheme), and emits the merged set in the requested format.
//
// Query params:
//
//	url=...        (repeatable) external subscription URL to fetch + merge.
//	format=clash|v2ray|plain|surge|quantumult|loon  (default clash)
//	alive=true|false         (default true; local pool filter)
//	country=|tier=|group=    (same filters as /api/sub, applied to the local pool)
//	limit=100                (cap the merged node count; lowest-latency first)
//	sort=latency|quality|country
//
// Security:
//
//   - URL must be http:// or https:// (file://, gopher://, … rejected).
//   - URL host must NOT resolve to a private/reserved IP range (SSRF guard via
//     entry.IsBlockedURL — loopback, RFC 1918, CGNAT, link-local incl. cloud
//     metadata 169.254.169.254, ULA, …). DNS resolution failure is also
//     rejected; we cannot prove the target is safe.
//   - Fetch has a 30s timeout and a 10 MiB body cap (source.SubscriptionFetcher).
//   - The same subToken gate as /api/sub applies. Unlike the legacy /api/sub
//     path, /api/sub/merge requires subToken unconditionally: the merge
//     endpoint actively fetches attacker-supplied URLs, so an unconfigured
//     token would expose an unauthenticated SSRF-adjacent surface. When
//     subToken is unset the endpoint returns 401 regardless of the request.
//
// DNS-rebinding limitation: an attacker controlling the authoritative resolver
// for a domain can return a public IP here (passing the check) and flip it to a
// private address before the upstream dial lands. This endpoint inherits the
// entry layer's pragmatic SSRF posture — it stops naive probes and direct-IP
// attacks, not a fully adversarial resolver.
func (s *Server) handleSubMerge(w http.ResponseWriter, r *http.Request) {
	// Token gate (fail-closed). /api/sub/merge requires subToken
	// unconditionally: it fetches attacker-supplied URLs, so it must never
	// be reachable without an authenticated subscription token. When subToken
	// is unset, refuse rather than serving anonymously.
	if s.subToken == "" {
		writeError(w, http.StatusUnauthorized, errSubTokenNotConfigured)
		return
	}
	if !subTokenMatches(r, s.subToken) {
		writeError(w, http.StatusUnauthorized, errSubTokenRequired)
		return
	}
	urls := r.URL.Query()["url"]
	if len(urls) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("at least one url= parameter is required"))
		return
	}
	if len(urls) > maxMergeURLs {
		writeError(w, http.StatusBadRequest, fmt.Errorf("too many url= parameters (max %d)", maxMergeURLs))
		return
	}

	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "clash"
	}
	// The merge endpoint accepts the same six formats as /api/sub. Any other
	// value (e.g. "ini", "xml") is rejected with 400 so a bad request fails fast
	// rather than silently falling back to clash. isKnownFormat is the shared
	// allowlist so adding a future format only touches one place.
	if !isKnownFormat(format) {
		writeError(w, http.StatusBadRequest, unknownFormatErr(format))
		return
	}

	// ssrfCheck is the SSRF guard. It defaults to entry.IsBlockedURL (strict:
	// loopback/private/reserved rejected) but can be overridden via the
	// WithSSRFCheck option — tests use it to allow the loopback httptest.Server
	// URLs the real guard would (correctly) refuse. Production callers never set
	// it, so the strict default applies.
	ssrfCheck := s.ssrfCheck
	if ssrfCheck == nil {
		ssrfCheck = entry.IsBlockedURL
	}

	// Fetch + parse each external URL, SSRF-checking each. A failed URL is
	// reported but does not abort the merge — the remaining URLs (and the local
	// pool) still produce a usable subscription. This mirrors how Clash clients
	// handle a flaky remote: they show what they got.
	fetcher := &source.SubscriptionFetcher{
		UserAgent: s.cfg.UserAgent,
		Timeout:   30 * time.Second,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	var merged []model.Proxy
	var fetchErrors []string
	for _, u := range urls {
		// SSRF guard BEFORE any network I/O. This is the load-bearing check: it
		// rejects file://, http+intranet-IP, and hostnames that resolve to
		// private ranges.
		if err := ssrfCheck(u); err != nil {
			fetchErrors = append(fetchErrors, fmt.Sprintf("%s: %v", u, err))
			continue
		}
		raws, err := source.FetchSubscription(ctx, fetcher, u)
		if err != nil {
			fetchErrors = append(fetchErrors, fmt.Sprintf("%s: %v", u, err))
			continue
		}
		for _, rp := range raws {
			// External subscriptions are assumed pre-verified: we set Alive=true
			// and Enabled=true so they flow into the output unchanged. NO liveness
			// probe is run (that is the whole point of the merge endpoint — it is a
			// passthrough converter, not a checker). Latency/country/IP-quality are
			// left zero so the merge output carries the upstream's nodes as-is.
			merged = append(merged, rawToProxyMerged(rp, "merge"))
		}
	}

	// Local pool's alive nodes (honoring the same filters as /api/sub).
	f := store.Filter{Alive: boolPtr(true)}
	if a := r.URL.Query().Get("alive"); a == "false" {
		f.Alive = nil
	}
	country := r.URL.Query().Get("country")
	tier := r.URL.Query().Get("tier")
	group := r.URL.Query().Get("group")
	if country != "" {
		f.Country = country
	}
	local, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if group != "" {
		local = filterByGroup(local, group)
	}
	if tier != "" {
		local = filterByTier(local, tier)
	}
	merged = append(merged, local...)

	// Cross-protocol dedup by host:port keeping the highest-priority scheme
	// (ss/trojan/vmess/hy2/anytls/vless/tuic > socks5 > socks4 > https > http).
	// This mirrors the scheduler's dedupByHostPort so the merged output never
	// contains two entries for the same IP:port.
	merged = dedupByHostPort(merged)

	// Sort before the limit so the best nodes survive the cap.
	sortProxies(merged, r.URL.Query().Get("sort"))
	if limit, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && limit > 0 && limit < len(merged) {
		merged = merged[:limit]
	}

	// Surface fetch failures as a warning header so the operator can see which
	// URLs were skipped without breaking the 200-OK subscription response.
	if len(fetchErrors) > 0 {
		w.Header().Set("x-merge-warnings", strconv.Itoa(len(fetchErrors)))
	}

	switch format {
	case "clash":
		opts := s.clashOpts
		opts.Name = "Astroxy-Merged"
		out, err := clash.Generate(merged, opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("content-type", "text/yaml; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-merged.yaml"`)
		w.Header().Set("subscription-userinfo", subUserInfo(merged))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy-Merged"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "v2ray":
		out := sub.V2Base64(merged)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-merged.txt"`)
		w.Header().Set("subscription-userinfo", subUserInfo(merged))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy-Merged"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "plain":
		out := sub.Plain(merged)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-merged-plain.txt"`)
		w.Header().Set("subscription-userinfo", subUserInfo(merged))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "surge":
		out := sub.Surge(merged)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-merged-surge.conf"`)
		w.Header().Set("subscription-userinfo", subUserInfo(merged))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy-Merged"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "quantumult":
		out := sub.Quantumult(merged)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-merged-quantumult.conf"`)
		w.Header().Set("subscription-userinfo", subUserInfo(merged))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy-Merged"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "loon":
		out := sub.Loon(merged)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="astroxy-merged-loon.conf"`)
		w.Header().Set("subscription-userinfo", subUserInfo(merged))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8("Astroxy-Merged"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	}
}

// rawToProxyMerged converts a RawProxy fetched from an external subscription
// into an alive, enabled Proxy. It is the merge endpoint's analogue of
// scheduler.DefaultRawToProxy — but it sets Alive=true (external subscriptions
// are assumed pre-verified by the operator who subscribed to them) and leaves
// check/lifecycle counters at zero. The Raw field carries the node name (set
// by the M3 fix in v2base64.go / clashyaml.go) so the Clash builder emits a
// readable node label.
func rawToProxyMerged(rp model.RawProxy, source string) model.Proxy {
	return model.Proxy{
		ID:        model.ProxyID(rp.Host, rp.Port, rp.Scheme),
		Host:      rp.Host,
		Port:      rp.Port,
		Scheme:    rp.Scheme,
		Username:  rp.Username,
		Password:  rp.Password,
		Source:    source,
		Raw:       rp.Raw,
		Transport: rp.Transport,
		Alive:     true,
		Enabled:   true,
		Name:      rp.Raw, // node name = Raw (set by the M3 fix)
	}
}

// schemePriority ranks schemes for host:port dedup in the merge endpoint. It
// mirrors scheduler.schemePriority exactly — encrypted/forwarding protocols
// (ss/trojan/vmess/hy2/anytls/vless/tuic) beat SOCKS5 beats SOCKS4 beats HTTPS
// beats HTTP. A node speaking ss at 1.2.3.4:8388 wins over a node speaking http
// at the same IP:port because the encrypted variant is harder to block and more
// anonymous. This duplicate exists because scheduler.schemePriority is
// unexported and the api package cannot depend on scheduler internals without
// an import cycle; the priorities are stable and a test pins them.
func schemePriority(scheme string) int {
	switch scheme {
	case model.SchemeSS, model.SchemeTrojan, model.SchemeVMess, model.SchemeHysteria2, model.SchemeAnyTLS, model.SchemeVLESS, model.SchemeTUIC:
		return 4
	case model.SchemeSocks5:
		return 3
	case model.SchemeSocks4:
		return 2
	case model.SchemeHTTPS:
		return 1
	default: // http and anything unknown
		return 0
	}
}

// dedupByHostPort collapses merged so each host:port appears at most once,
// keeping the highest-priority scheme per endpoint. It mirrors
// scheduler.dedupByHostPort — the api package has its own copy because the
// scheduler's is unexported.
func dedupByHostPort(merged []model.Proxy) []model.Proxy {
	if len(merged) <= 1 {
		return merged
	}
	type pick struct {
		index int
		prio  int
	}
	best := make(map[string]pick, len(merged))
	for i, p := range merged {
		key := strings.ToLower(p.Host) + ":" + strconv.Itoa(p.Port)
		pr := schemePriority(p.Scheme)
		cur, ok := best[key]
		if !ok || pr > cur.prio {
			best[key] = pick{index: i, prio: pr}
		}
	}
	idxByIDx := make([]int, 0, len(best))
	for _, pk := range best {
		idxByIDx = append(idxByIDx, pk.index)
	}
	sort.Ints(idxByIDx)
	out := make([]model.Proxy, 0, len(best))
	for _, i := range idxByIDx {
		out = append(out, merged[i])
	}
	return out
}

// subTokenMatches reports whether the request carries the configured subscription
// token via the ?token= query parameter or the X-Sub-Token header. The comparison
// is constant-time to avoid leaking the token through timing side-channels.
func subTokenMatches(r *http.Request, expected string) bool {
	got := r.URL.Query().Get("token")
	if got == "" {
		got = r.Header.Get("X-Sub-Token")
	}
	if len(got) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}
