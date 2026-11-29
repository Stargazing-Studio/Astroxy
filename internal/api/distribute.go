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
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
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
	Receipts       map[string]string `json:"receipts,omitempty"`
	Returned       int               `json:"returned"`
	UniqueExitIPs  int               `json:"uniqueExitIPs"`
	UnknownExitIPs int               `json:"unknownExitIPs"`
	HealthView     string            `json:"healthView,omitempty"`
	Nodes          []nodeDTO         `json:"nodes"`
	Total          int               `json:"total"`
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
	Scenarios      []string       `json:"scenarios"`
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
	case "json", "clash", "v2ray", "plain", "surge", "quantumult", "loon", "sing-box", "mihomo":
	default:
		writeError(w, http.StatusBadRequest, unknownFormatErr(format))
		return
	}

	f := store.Filter{Alive: boolPtr(true), Enabled: boolPtr(true), Country: q.Get("country"), Anonymity: q.Get("anonymity"), Source: q.Get("source"), SourceID: q.Get("sourceId")}
	candidates, err := s.candidates(r, candidateOptions{Filter: f, AliveOnly: true, Format: format, Group: q.Get("group"), Tier: q.Get("tier")})
	if err != nil {
		writeCandidateError(w, err)
		return
	}
	if q.Get("protocol") != "" || q.Get("qualityType") != "" || q.Get("client") == "env" {
		protocols := map[string]bool{}
		for _, v := range strings.Split(q.Get("protocol"), ",") {
			protocols[schemeFromProtocol(strings.TrimSpace(v))] = true
		}
		filtered := candidates[:0]
		for _, p := range candidates {
			if q.Get("protocol") != "" && !protocols[p.Scheme] {
				continue
			}
			if q.Get("qualityType") != "" && p.IPQualityType != q.Get("qualityType") {
				continue
			}
			if q.Get("client") == "env" && (len(p.Relays) > 0 || p.Transport != nil || (p.Scheme != "http" && p.Scheme != "https" && p.Scheme != "socks5")) {
				continue
			}
			filtered = append(filtered, p)
		}
		candidates = filtered
	}
	if target := q.Get("target"); target != "" {
		if service, ok := s.entry.(interface {
			FilterScopedDistributionCandidates(context.Context, string, string, string, []model.Proxy) []model.Proxy
		}); ok {
			candidates = service.FilterScopedDistributionCandidates(r.Context(), q.Get("profile"), r.Header.Get("X-API-Key"), target, candidates)
		}
	}
	totalAvailable := len(candidates)

	// Select up to `count` DISTINCT nodes (without replacement). See
	// selectDistinct for why replacing-and-deduping was wrong.
	selected := selectDistinct(strategy, candidates, count)
	var named bool
	selected, named = outputNames(w, r, selected)
	if !named {
		return
	}
	selectionHeaders(w, selected, totalAvailable)

	if format == "json" {
		dtos := make([]nodeDTO, 0, len(selected))
		for _, p := range selected {
			dto := s.nodeDTO(p)
			if probeView(r) != "" {
				dto = nodeDTOWithMetrics(p, s.metrics)
				if proxydial.SupportedBy(s.engine, p) {
					dto.Capabilities.Probe = proxydial.Support{Supported: true}
					dto.Capabilities.Forward = proxydial.Support{Supported: true}
				}
			}
			dto.HealthView = probeView(r)
			dtos = append(dtos, dto)
		}
		var receipts map[string]string
		if service, ok := s.entry.(interface {
			ClientIdentity(string, string) (string, string, bool)
			IssueScopedDistributionReceipt(string, string, string, string) string
		}); ok && q.Get("target") != "" {
			if clientID, _, valid := service.ClientIdentity(r.Header.Get("X-API-Key"), q.Get("profile")); valid {
				receipts = map[string]string{}
				for _, p := range selected {
					if receipt := service.IssueScopedDistributionReceipt(q.Get("profile"), clientID, p.ID, q.Get("target")); receipt != "" {
						receipts[p.ID] = receipt
					}
				}
			}
		}
		known, unknown := exitCounts(selected)
		writeJSON(w, http.StatusOK, distributeResponse{
			Receipts: receipts, Returned: len(selected), UniqueExitIPs: known, UnknownExitIPs: unknown,
			Nodes:      dtos,
			Total:      totalAvailable,
			HealthView: probeView(r),
		})
		return
	}

	// Non-JSON formats mirror /api/sub output but contain only the selected
	// nodes.
	if !s.nativeSubscription(w, r, selected, format) {
		writeSubscriptionFormat(w, r, selected, format, "Astroxy-Distributed", s.subscriptionMetadataFor(r))
	}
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
	names, err := s.scenarioNames(r)
	if err != nil {
		writeCandidateError(w, err)
		return
	}
	ps, err := s.candidates(r, candidateOptions{Filter: store.Filter{Alive: boolPtr(true)}, AliveOnly: true, Format: "json"})
	if err != nil {
		writeCandidateError(w, err)
		return
	}

	resp := distributeStatsResponse{
		Scenarios:  names,
		ByCountry:  map[string]int{},
		ByTier:     map[string]int{},
		ByProtocol: map[string]int{},
	}
	for _, p := range ps {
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
func writeSubscriptionFormat(w http.ResponseWriter, r *http.Request, ps []model.Proxy, format, name string, options ...config.SubscriptionConfig) {
	metadata := config.SubscriptionConfig{}
	if len(options) > 0 {
		metadata = options[0]
	}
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
		subscriptionHeaders(w, name, strings.ToLower(name)+".yaml", metadata)

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "v2ray":
		out := sub.V2Base64(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		subscriptionHeaders(w, name, strings.ToLower(name)+".txt", metadata)

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "plain":
		out := sub.Plain(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		subscriptionHeaders(w, name, strings.ToLower(name)+"-plain.txt", metadata)

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "surge":
		out := sub.Surge(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		subscriptionHeaders(w, name, strings.ToLower(name)+"-surge.conf", metadata)

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "quantumult":
		out := sub.Quantumult(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		subscriptionHeaders(w, name, strings.ToLower(name)+"-quantumult.conf", metadata)

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "loon":
		out := sub.Loon(ps)
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		subscriptionHeaders(w, name, strings.ToLower(name)+"-loon.conf", metadata)

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	default:
		writeError(w, http.StatusBadRequest, unknownFormatErr(format))
	}
}
