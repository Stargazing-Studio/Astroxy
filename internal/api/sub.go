package api

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
)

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

// handleSub returns the subscription in clash, v2ray (base64) or plain format.
// Query params:
//
//	format=clash|v2ray|plain  (default clash)
//	alive=true|false          (default true; set false to include dead nodes)
//	country=US                (filter by country code)
//	tier=fast                 (filter by speed tier)
//	group=country-US|tier-fast (filter by generated group label)
//	limit=100                 (cap the node count; lowest-latency first)
//	sort=latency|quality|country  (ordering before the limit is applied)
func (s *Server) handleSub(w http.ResponseWriter, r *http.Request) {
	// Optional token gate. When subToken is configured, the request must carry
	// ?token=<subToken> (or the X-Sub-Token header). This lets an operator share
	// a subscription URL without exposing the full pool anonymously. When unset
	// the endpoint stays public (Clash clients have no session).
	if s.subToken != "" && r.URL.Query().Get("token") != s.subToken && r.Header.Get("X-Sub-Token") != s.subToken {
		writeError(w, http.StatusUnauthorized, fmt.Errorf("subscription token required"))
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
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown format %q", format))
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
		"clashUrl": base + "/api/sub?format=clash",
		"v2rayUrl": base + "/api/sub?format=v2ray",
		"plainUrl": base + "/api/sub?format=plain",
		"groups":   groups,
		"stats": map[string]any{
			"total":     total,
			"byCountry": byCountry,
			"byTier":    byTier,
			"byScheme":  byScheme,
		},
	})
}

// sortProxies orders the slice in place by the requested key. Default and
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

// filterByGroup narrows the proxy list to a single group label.
func filterByGroup(ps []model.Proxy, group string) []model.Proxy {
	var out []model.Proxy
	target := strings.TrimPrefix(group, "country-")
	target = strings.TrimPrefix(target, "tier-")
	for _, p := range ps {
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		if strings.EqualFold(c, target) || model.SpeedTier(p.LatencyMs) == target {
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
