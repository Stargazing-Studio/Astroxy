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
	Nodes     []nodeDTO           `json:"nodes"`
	Refreshed int                 `json:"refreshed"`
	Errors    []map[string]string `json:"errors,omitempty"`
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
//
// Nodes are selected without replacement, so `count` distinct nodes are
// returned whenever the candidate pool is large enough. "round-robin" (and its
// alias "top-n") is deterministic top-N in store order: there is no
// cross-request rotation cursor, so a stateless call with count=1 returns the
// same first node every time. Use random/weighted for per-call variation.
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
		writeError(w, http.StatusBadRequest, unknownFormatErr(format))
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
	f.SourceID = q.Get("sourceId")
	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	// Filter to enabled nodes and apply tier + exportability. Exportability is
	// a capability of the TARGET CLIENT, not of Astroxy's local forwarder: an
	// external client consumes the node itself, so the distributor must not
	// hide VLESS/HY2/AnyTLS/TUIC just because the in-process entry cannot dial
	// them (that filter belongs to the entry selector, not this path). We keep
	// only schemes the requested subscription formats can render.
	var candidates []model.Proxy
	for _, p := range ps {
		if !p.Enabled || !p.HealthFresh(s.nowT()) {
			continue
		}
		if p.Status == model.StatusBlacklisted || p.Status == model.StatusDisabled {
			continue
		}
		if !proxydial.Exportable(p) {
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
	// the candidate loop so it composes with the tier/exportability filters.
	if group := q.Get("group"); group != "" {
		candidates = filterByGroup(candidates, group)
	}
	if format != "json" {
		candidates = renderableNodes(candidates, format)
	}
	totalAvailable := len(candidates)

	// Select up to `count` DISTINCT nodes (without replacement). See
	// selectDistinct for why replacing-and-deduping was wrong.
	selected := selectDistinct(strategy, candidates, count)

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
	seen := make(map[string]bool)
	failures := make([]map[string]string, 0)
	for _, id := range body.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		p, err := s.store.Get(r.Context(), id)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				failures = append(failures, map[string]string{"id": id, "error": err.Error()})
			}
			continue
		}
		toCheck = append(toCheck, p)
	}
	if len(toCheck) == 0 {
		writeJSON(w, http.StatusOK, refreshResponse{
			Nodes:     []nodeDTO{},
			Refreshed: 0,
			Errors:    failures,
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
	if err := r.Context().Err(); err != nil {
		writeError(w, http.StatusRequestTimeout, err)
		return
	}

	// Persist updated state and build DTOs.
	dtos := make([]nodeDTO, 0, len(checked))
	refreshed := 0
	for _, p := range checked {
		if s.checker != nil {
			if p.LastCheck.IsZero() {
				p.LastCheck = s.nowT()
			}
			p.Status = deriveProbeStatus(p)
			if p.Alive {
				p.LastSuccessAt = p.LastCheck
				p.SuccessCount++
			} else {
				p.LastFailureAt = p.LastCheck
				p.FailureCount++
			}
		}
		if s.checker == nil {
			dtos = append(dtos, s.nodeDTO(p))
			continue
		}
		p, err := s.persistProbe(r.Context(), p)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				failures = append(failures, map[string]string{"id": p.ID, "error": err.Error()})
			}
			continue
		}
		refreshed++
		dtos = append(dtos, s.nodeDTO(p))
	}
	writeJSON(w, http.StatusOK, refreshResponse{
		Nodes:     dtos,
		Refreshed: refreshed,
		Errors:    failures,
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
		if !p.Enabled || !p.HealthFresh(s.nowT()) {
			continue
		}
		if p.Status == model.StatusBlacklisted || p.Status == model.StatusDisabled {
			continue
		}
		// Only count nodes the target client can consume, matching the
		// /api/distribute candidate filter. A "totalAvailable" tied to the
		// entry's local forwardability would under-report the pool by every
		// vless/hy2/anytls/tuic node an external client can actually use.
		if !proxydial.Exportable(p) {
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

// selectDistinct picks up to count distinct nodes with the named strategy,
// selecting WITHOUT replacement: after each pick the chosen node is removed
// from the working set. Repeatedly selecting from the full candidate list and
// deduping the result fails whenever the strategy ignores its input order —
// least-latency and least-connections return the same best node every call, so
// count=2 over two candidates yielded one; random/weighted could likewise
// under-fill. Removal guarantees `count` distinct nodes whenever the pool is
// large enough.
//
// Round-robin (the default, plus its "top-n"/unknown aliases) is not a
// cursor-advancing rotation here: it is the deterministic top-N in the
// candidates' store order (the first `count` entries), as documented on
// handleDistribute. Driving the stateful roundRobinSelector over a shrinking
// slice would instead skip entries (its internal cursor advances while the list
// shrinks, so a 4-node pool with count=2 returned [0,2]), contradicting that
// documentation.
func selectDistinct(strategy string, candidates []model.Proxy, count int) []model.Proxy {
	if count <= 0 || len(candidates) == 0 {
		return nil
	}
	switch strategy {
	case entry.StrategyRandom, entry.StrategyLeastLatency,
		entry.StrategyLeastConnections, entry.StrategyWeighted:
		// Stateless/random strategies: pick without replacement.
	default:
		n := min(count, len(candidates))
		return append([]model.Proxy(nil), candidates[:n]...)
	}
	remaining := append([]model.Proxy(nil), candidates...)
	selector := entry.NewSelector(strategy)
	selected := make([]model.Proxy, 0, min(count, len(remaining)))
	for len(selected) < count && len(remaining) > 0 {
		node, ok := selector.Select(remaining)
		if !ok {
			break
		}
		selected = append(selected, node)
		for j := range remaining {
			if remaining[j].ID == node.ID {
				remaining = append(remaining[:j], remaining[j+1:]...)
				break
			}
		}
	}
	return selected
}

// writeSubscriptionFormat emits the given nodes in one of the six subscription
// formats, mirroring /api/sub's output but for a distribute-selected subset.
// name is used for the Clash profile name and download filename. An unknown
// format falls back to 400 so the distribute allowlist (validated upstream in
// handleDistribute) and this writer stay consistent.
func writeSubscriptionFormat(w http.ResponseWriter, r *http.Request, ps []model.Proxy, format, name string) {
	ps = renderableNodes(ps, format)
	switch format {
	case "clash":
		// Drop nodes the renderer cannot represent (e.g. socks4) before
		// counting, so subscription-userinfo covers exactly the emitted body.
		// OnlyAlive/OnlyActive are already enforced on the candidate set, so
		// disabling the renderer's own copies makes it a pure scheme filter.
		opts := clash.Options{Name: name, OnlyAlive: boolPtr(false), OnlyActive: boolPtr(false)}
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
		writeError(w, http.StatusBadRequest, unknownFormatErr(format))
	}
}
