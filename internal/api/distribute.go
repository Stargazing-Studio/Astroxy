// This file implements the node distribution API under /api/distribute.
// These endpoints let authenticated clients fetch, refresh, and get statistics
// on available proxy nodes. In distributor mode they are the core function; in
// proxy mode they are still available behind the same auth middleware so an
// operator can query the pool programmatically.
//
// Authentication is handled by authMiddleware (session token / ?token= / cookie)
// with an additional X-API-Key path that accepts per-client entry keys via the
// KeyManager hook — this lets distributor clients authenticate without a web
// session.
package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
)

// maxDistributeCount caps the number of nodes a single /api/distribute call can
// return, bounding the response size and selector work.
const maxDistributeCount = 500

// distributeResponse is the JSON payload for GET /api/distribute?format=json.
type distributeResponse struct {
	Nodes []nodeDTO `json:"nodes"`
	Total int       `json:"total"`
}

// refreshBody is the POST /api/distribute/refresh request body.
type refreshBody struct {
	IDs []string `json:"ids"`
}

// refreshResponse is the POST /api/distribute/refresh response.
type refreshResponse struct {
	Nodes    []nodeDTO `json:"nodes"`
	Refreshed int      `json:"refreshed"`
}

// distributeStatsResponse is the GET /api/distribute/stats response.
type distributeStatsResponse struct {
	TotalAvailable int            `json:"totalAvailable"`
	ByCountry      map[string]int `json:"byCountry"`
	ByTier         map[string]int `json:"byTier"`
	ByProtocol     map[string]int `json:"byProtocol"`
}

// handleDistribute returns selected nodes to a distributor client. It fetches
// healthy + enabled nodes from the store, applies optional country/tier filters,
// selects `count` nodes via the named strategy, and emits the result in the
// requested format (json/clash/v2ray/plain).
//
// Query params:
//
//	count    (int, default 1, max 500) — number of nodes to select
//	strategy (string, default round-robin) — round-robin/random/least-latency/
//	          least-connections/weighted
//	country  (string) — filter by ISO-3166 alpha-2 country code
//	tier     (string) — filter by speed tier (ultrafast/fast/medium/slow/auto)
//	format   (string, default json) — json/clash/v2ray/plain
func (s *Server) handleDistribute(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	count := 1
	if c := q.Get("count"); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, errors.New("invalid count"))
			return
		}
		if n > maxDistributeCount {
			n = maxDistributeCount
		}
		count = n
	}

	strategy := strings.TrimSpace(q.Get("strategy"))
	if strategy == "" {
		strategy = entry.StrategyRoundRobin
	}

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "json"
	}
	switch format {
	case "json", "clash", "v2ray", "plain", "surge", "quantumult", "loon":
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown format %q", format))
		return
	}

	// Fetch healthy + enabled nodes. The store's Alive filter handles the
	// alive flag; Enabled is pushed into the store.Filter (new) so the engine
	// prunes disabled nodes before the candidate loop, and we keep the
	// explicit Status != blacklisted/disabled guard as a defence-in-depth
	// check (a healthy node that is disabled has Status "disabled" but may
	// also carry Enabled=true if the two got out of sync — the store filter
	// is the fast path, the loop is the correctness backstop).
	f := store.Filter{Alive: boolPtr(true), Enabled: boolPtr(true)}
	if country := q.Get("country"); country != "" {
		f.Country = country
	}
	if anon := q.Get("anonymity"); anon != "" {
		f.Anonymity = anon
	}
	if src := q.Get("source"); src != "" {
		f.Source = src
	}
	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	// Filter to enabled nodes and apply tier + forwardability. The forwardable
	// check mirrors the entry service's storeNodeSource.HealthyNodes filter so a
	// distributor client never receives a node the in-process forwarder cannot
	// actually speak (vless/hy2/anytls/tuic, or any scheme proxydial doesn't
	// implement) — otherwise the client gets a connection that immediately fails.
	// In distributor mode this is the core guarantee: every distributed node is
	// consumable by a standard v2ray/clash client; in proxy mode it keeps the
	// operator's programmatic query consistent with the entry selector.
	var candidates []model.Proxy
	for _, p := range ps {
		if !p.Enabled {
			continue
		}
		if p.Status == model.StatusBlacklisted || p.Status == model.StatusDisabled {
			continue
		}
		if !proxydial.Forwardable(p) {
			continue
		}
		if tier := q.Get("tier"); tier != "" {
			if model.SpeedTier(p.LatencyMs) != tier {
				continue
			}
		}
		candidates = append(candidates, p)
	}
	// group narrows the candidate set to a generated group label (the same
	// country-XX / tier-XX / protocol-XX labels /api/sub uses), applied after
	// the candidate loop so it composes with the tier/forwardability filters.
	if group := q.Get("group"); group != "" {
		candidates = filterByGroup(candidates, group)
	}
	totalAvailable := len(candidates)

	// Select `count` nodes via the strategy. For count > len(candidates) we
	// return what we have (the selector wraps or returns all). We create a
	// fresh selector per request so round-robin state is per-call (stateless
	// from the client's perspective); a future enhancement could keep a
	// per-client round-robin cursor, but per-request is correct and simple.
	selector := entry.NewSelector(strategy)
	selected := make([]model.Proxy, 0, count)
	for i := 0; i < count; i++ {
		node, ok := selector.Select(candidates)
		if !ok {
			break
		}
		selected = append(selected, node)
	}

	// Dedup selected by ID so round-robin over a small pool does not return
	// the same node `count` times. We keep the first occurrence.
	selected = dedupSelectedByID(selected)

	if format == "json" {
		dtos := make([]nodeDTO, 0, len(selected))
		for _, p := range selected {
			dtos = append(dtos, s.nodeDTO(p))
		}
		writeJSON(w, http.StatusOK, distributeResponse{
			Nodes: dtos,
			Total: totalAvailable,
		})
		return
	}

	// Non-JSON formats mirror /api/sub output but contain only the selected
	// nodes.
	writeSubscriptionFormat(w, r, selected, format, "Astroxy-Distributed")
}

// handleDistributeRefresh re-probes the specified nodes and returns their
// updated state. The body is {"ids": ["node-id1", ...]}. Each node is fetched
// from the store, re-checked via the checker (when wired), persisted, and
// returned in the response. Nodes not found are silently skipped (the refreshed
// count reflects only the nodes that were actually re-probed).
func (s *Server) handleDistributeRefresh(w http.ResponseWriter, r *http.Request) {
	var body refreshBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(body.IDs) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("ids is required"))
		return
	}
	if len(body.IDs) > maxDistributeCount {
		writeError(w, http.StatusBadRequest, fmt.Errorf("too many ids (max %d)", maxDistributeCount))
		return
	}

	// Fetch all requested nodes from the store.
	var toCheck []model.Proxy
	for _, id := range body.IDs {
		p, err := s.store.Get(r.Context(), id)
		if err != nil {
			continue // skip not-found
		}
		toCheck = append(toCheck, p)
	}
	if len(toCheck) == 0 {
		writeJSON(w, http.StatusOK, refreshResponse{
			Nodes:     []nodeDTO{},
			Refreshed: 0,
		})
		return
	}

	// Re-probe via the checker when available. When no checker is wired
	// (tests / dev), return the last-known state.
	var checked []model.Proxy
	if s.checker != nil {
		checked = s.checker.Check(r.Context(), toCheck)
	} else {
		checked = toCheck
	}

	// Persist updated state and build DTOs.
	dtos := make([]nodeDTO, 0, len(checked))
	refreshed := 0
	for _, p := range checked {
		if s.checker != nil {
			p.LastCheck = s.nowT()
			p.Status = deriveProbeStatus(p)
			if p.Alive {
				p.LastSuccessAt = p.LastCheck
				p.SuccessCount++
			} else {
				p.LastFailureAt = p.LastCheck
				p.FailureCount++
			}
		}
		if err := s.store.Save(r.Context(), p); err != nil {
			continue
		}
		refreshed++
		dtos = append(dtos, s.nodeDTO(p))
	}
	writeJSON(w, http.StatusOK, refreshResponse{
		Nodes:     dtos,
		Refreshed: refreshed,
	})
}

// handleDistributeStats returns aggregate statistics about the available (healthy
// + enabled) node pool: total count, breakdown by country, tier, and protocol.
func (s *Server) handleDistributeStats(w http.ResponseWriter, r *http.Request) {
	f := store.Filter{Alive: boolPtr(true)}
	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	resp := distributeStatsResponse{
		ByCountry:  map[string]int{},
		ByTier:     map[string]int{},
		ByProtocol: map[string]int{},
	}
	for _, p := range ps {
		if !p.Enabled {
			continue
		}
		if p.Status == model.StatusBlacklisted || p.Status == model.StatusDisabled {
			continue
		}
		// Only count nodes the pool can actually forward, matching the
		// /api/distribute candidate filter. A "totalAvailable" that includes
		// vless/hy2/anytls/tuic nodes would mislead a distributor client that
		// treats the stats as the selectable pool size.
		if !proxydial.Forwardable(p) {
			continue
		}
		resp.TotalAvailable++
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		resp.ByCountry[c]++
		resp.ByTier[model.SpeedTier(p.LatencyMs)]++
		resp.ByProtocol[protocolLabel(p.Scheme)]++
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- helpers ---------------------------------------------------------------

// dedupSelectedByID removes duplicate nodes (by ID) from the selected slice,
// keeping the first occurrence. This prevents a round-robin selector from
// returning the same node multiple times when count exceeds the candidate pool.
func dedupSelectedByID(selected []model.Proxy) []model.Proxy {
	if len(selected) <= 1 {
		return selected
	}
	seen := make(map[string]bool, len(selected))
	out := selected[:0]
	for _, p := range selected {
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	return out
}

// writeSubscriptionFormat emits the given nodes in one of the six subscription
// formats, mirroring /api/sub's output but for a distribute-selected subset.
// name is used for the Clash profile name and download filename. An unknown
// format falls back to 400 so the distribute allowlist (validated upstream in
// handleDistribute) and this writer stay consistent.
func writeSubscriptionFormat(w http.ResponseWriter, r *http.Request, ps []model.Proxy, format, name string) {
	switch format {
	case "clash":
		opts := clash.Options{Name: name}
		out, err := clash.Generate(ps, opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("content-type", "text/yaml; charset=utf-8")
		w.Header().Set("content-disposition", fmt.Sprintf(`attachment; filename="%s.yaml"`, strings.ToLower(name)))
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8(name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "v2ray":
		out := sub.V2Base64(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", fmt.Sprintf(`attachment; filename="%s.txt"`, strings.ToLower(name)))
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8(name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "plain":
		out := sub.Plain(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", fmt.Sprintf(`attachment; filename="%s-plain.txt"`, strings.ToLower(name)))
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "surge":
		out := sub.Surge(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", fmt.Sprintf(`attachment; filename="%s-surge.conf"`, strings.ToLower(name)))
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8(name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "quantumult":
		out := sub.Quantumult(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", fmt.Sprintf(`attachment; filename="%s-quantumult.conf"`, strings.ToLower(name)))
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8(name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "loon":
		out := sub.Loon(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.Header().Set("content-disposition", fmt.Sprintf(`attachment; filename="%s-loon.conf"`, strings.ToLower(name)))
		w.Header().Set("subscription-userinfo", subUserInfo(ps))
		w.Header().Set("profile-update-interval", "1")
		w.Header().Set("profile-title", base64UTF8(name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown format %q", format))
	}
}
