package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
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

// handleSub returns the subscription in clash or plain format.
func (s *Server) handleSub(w http.ResponseWriter, r *http.Request) {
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
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "plain":
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		for _, p := range ps {
			fmt.Fprintf(w, "%s://%s:%d\n", p.Scheme, p.Host, p.Port)
		}
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown format %q", format))
	}
}

// handleSubMeta returns subscription metadata for the Subscriptions page.
func (s *Server) handleSubMeta(w http.ResponseWriter, r *http.Request) {
	base := basePath(r)
	groups := []map[string]any{
		{"name": "ALL", "type": "select", "count": 0},
		{"name": "by-country", "type": "select", "count": 0},
		{"name": "by-tier", "type": "url-test", "count": 0},
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"clashUrl": base + "/api/sub?format=clash",
		"plainUrl": base + "/api/sub?format=plain",
		"groups":   groups,
	})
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
