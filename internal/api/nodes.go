package api

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
)

// nodeCreateBody is the POST /api/nodes body.
type nodeCreateBody struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Region   string `json:"region"`
	Country  string `json:"country"`
	Enabled  *bool  `json:"enabled"`
	Source   string `json:"source"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// maxBulkNodes caps the number of node IDs a single POST /api/nodes/bulk
// request may carry. The "probe" action runs store.Get + checker.Check +
// store.Save per ID synchronously, so an unbounded list blocks the API and
// pins checker capacity. 500 matches maxDistributeCount in distribute.go;
// kept as a separate constant (rather than reusing maxDistributeCount) to
// keep the nodes-package concerns local, with this cross-reference.
const maxBulkNodes = 500

// nodeDTO builds a node DTO and overlays the real forward success/failure
// counters from the metrics store (s.metrics may be nil in tests).
func (s *Server) nodeDTO(p model.Proxy) nodeDTO {
	s.cfgMu.RLock()
	plans := append([]model.ScenarioTemplate(nil), s.cfg.Checker.Scenarios...)
	s.cfgMu.RUnlock()
	p.ScenarioView(plans, s.nowT())
	d := nodeDTOWithMetrics(p, s.metrics)
	if proxydial.SupportedBy(s.engine, p) {
		d.Capabilities.Probe = proxydial.Support{Supported: true}
		d.Capabilities.Forward = proxydial.Support{Supported: true}
	}
	if p.Enabled && p.Status != model.StatusDisabled && p.Status != model.StatusBlacklisted && !d.Capabilities.Probe.Supported {
		d.StatusReason = d.Capabilities.Probe.Reason
	}
	return d
}

// handleNodesList returns the paginated, filtered, sorted node list.
func (s *Server) handleNodesList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, err := parseNodeFilter(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if q.Get("selection_id") == "" && q.Get("batch") == "" && q.Get("capability") == "" && f.Anonymity == "" && (q.Get("sort") == "" || q.Get("sort") == "id" || q.Get("sort") == "pinned") {
		page, size := parsePage(q.Get("page"), q.Get("size"))
		offset := math.MaxInt
		if page-1 <= math.MaxInt/size {
			offset = (page - 1) * size
		}
		result, err := store.QueryNodes(r.Context(), s.store, store.NodeQuery{PinnedFirst: q.Get("sort") == "pinned", Filter: f, Offset: offset, Limit: size, Descending: strings.EqualFold(q.Get("dir"), "desc")})
		if err != nil {
			writeError(w, statusForErr(err), err)
			return
		}
		items := make([]nodeDTO, 0, len(result.Items))
		for _, p := range result.Items {
			items = append(items, s.nodeDTO(p))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": result.Total})
		return
	}
	ps, err := s.listNodeSelection(r, f)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	sortNodes(ps, q.Get("sort"), q.Get("dir"))

	total := len(ps)
	page, size := parsePage(q.Get("page"), q.Get("size"))
	start := total
	if page-1 <= total/size {
		start = min((page-1)*size, total)
	}
	end := start + size
	if end > total {
		end = total
	}
	pageItems := ps[start:end]
	items := make([]nodeDTO, 0, len(pageItems))
	for _, p := range pageItems {
		d := s.nodeDTO(p)
		if probeView(r) != "" {
			d = toNodeDTO(p)
			d.HealthView = probeView(r)
		}
		items = append(items, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// handleNodesExport streams the filtered node list as CSV or share links. It
// reuses the same Filter query parsing as handleNodesList (minus pagination,
// since the export is a single file) and applies the same sort, so an
// operator exporting "VMess in Europe, sorted by latency" gets exactly the
// rows the table shows. rbacAllowed lets every authenticated role GET
// /api/nodes/export (it is not /api/users*), which is intentional: a viewer
// can already read the full node list through the table, so CSV is a
// convenience, not a privilege escalation; the sensitive surfaces remain
// admin/operator-only.
func (s *Server) handleNodesExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	format := strings.ToLower(q.Get("format"))
	if format != "" && format != "csv" && format != "plain" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("unsupported export format %q (use csv or plain)", q.Get("format")))
		return
	}
	f, err := parseNodeFilter(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ps, err := s.listNodeSelection(r, f)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	sortNodes(ps, q.Get("sort"), q.Get("dir"))

	var named bool
	ps, named = outputNames(w, r, ps)
	if !named {
		return
	}
	if format == "plain" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="astroxy-nodes.txt"`)
		_, _ = w.Write(sub.Plain(ps))
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="astroxy-nodes.csv"`)
	// A UTF-8 BOM so Excel opens the file with the right encoding instead of
	// mangling non-ASCII node names/countries into mojibake.
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

	cw := csv.NewWriter(w)
	header := []string{
		"id", "name", "host", "port", "protocol",
		"country", "country_code", "region", "tier",
		"status", "enabled", "anonymity",
		"latency_ms", "source",
		"success_count", "failure_count",
		"forward_success", "forward_failure",
		"latest_error",
		"probe_supported", "forward_supported", "export_formats",
	}
	if err := cw.Write(header); err != nil {
		return
	}
	for _, p := range ps {
		d := s.nodeDTO(p)
		if err := cw.Write([]string{
			p.ID,
			p.DisplayName(),
			p.Host,
			itoaN(p.Port),
			protocolLabel(p.Scheme),
			p.CountryName,
			p.Country,
			regionOr(p),
			model.SpeedTier(p.LatencyMs),
			string(p.CurrentStatus()),
			boolStr(p.Enabled),
			p.AnonymityOrUnknown(),
			itoaN(p.LatencyMs),
			p.Source,
			itoaN(p.SuccessCount),
			itoaN(p.FailureCount),
			itoaN(d.ForwardSuccessCount),
			itoaN(d.ForwardFailureCount),
			p.LatestCheckError(),
			boolStr(d.Capabilities.Probe.Supported), boolStr(d.Capabilities.Forward.Supported), strings.Join(exportFormats(d.Capabilities), "|"),
		}); err != nil {
			return
		}
	}
	cw.Flush()
}

// parseNodeFilter builds a store.Filter from the query string shared by the
// node list and CSV export endpoints. Returns an error on a malformed alive
// / enabled flag so the caller can 400 instead of silently treating it as
// "any".
func parseNodeFilter(q url.Values) (store.Filter, error) {
	if err := validateCapability(q); err != nil {
		return store.Filter{}, err
	}
	f := store.Filter{
		Country:   q.Get("country"),
		Scheme:    schemeFromProtocol(q.Get("protocol")),
		Region:    q.Get("region"),
		Status:    q.Get("status"),
		Tier:      q.Get("tier"),
		Search:    q.Get("search"),
		Source:    q.Get("source"),
		SourceID:  q.Get("sourceId"),
		Anonymity: q.Get("anonymity"),
	}
	if q.Get("protocol") != "" && f.Scheme == "" {
		return f, errors.New("unknown node protocol")
	}
	if a := q.Get("alive"); a != "" {
		b, err := parseBool(a)
		if err != nil {
			return f, errors.New("invalid alive")
		}
		f.Alive = &b
	}
	if e := q.Get("enabled"); e != "" {
		b, err := parseBool(e)
		if err != nil {
			return f, errors.New("invalid enabled")
		}
		f.Enabled = &b
	}
	return f, nil
}

// boolStr renders a bool as the lowercase string CSV consumers expect.
func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// handleNodeGet returns a single node or 404.
func (s *Server) handleNodeGet(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	dto := s.nodeDTO(p)
	dto.Observation = p.Observation
	if s.metrics != nil {
		recent := s.metrics.RecentForward(p.ID)
		dto.RecentForward = &recent
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleNodeCreate adds a manual node (201).
func (s *Server) handleNodeCreate(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	var body nodeCreateBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	scheme := schemeFromProtocol(body.Protocol)
	if body.Protocol != "" && scheme == "" {
		writeError(w, http.StatusBadRequest, errors.New("unknown node protocol"))
		return
	}
	if scheme == "" {
		scheme = model.SchemeHTTP
	}
	if body.Host == "" || body.Port < 1 || body.Port > 65535 {
		writeError(w, http.StatusBadRequest, errors.New("host and port (1-65535) required"))
		return
	}
	p := model.Proxy{
		Name:        body.Name,
		Host:        body.Host,
		Port:        body.Port,
		Scheme:      scheme,
		Username:    body.Username,
		Password:    body.Password,
		Source:      orDefault(body.Source, "manual"),
		UserManaged: true,
		Country:     body.Country,
		Region:      body.Region,
		Enabled:     true,
		Status:      model.StatusPending,
		CreatedAt:   s.nowT(),
	}
	p.Host = strings.TrimSpace(p.Host)
	if err := validateNodeAddress(p); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Identity covers the same config-semantic fields as the dedup key, so a
	// manually-added node with credentials does not collide with a
	// different-credential node on the same host:port.
	p.ConfigHash = model.ConfigHashOf(p)
	p.ID = model.ProxyIdentity(p)
	if _, err := s.store.Get(r.Context(), p.ID); err == nil {
		writeError(w, http.StatusConflict, errors.New("node already exists"))
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if body.Enabled != nil {
		p.Enabled = *body.Enabled
	}
	if p.Region == "" {
		p.Region = geo.RegionOf(p.Country)
	}
	if p.Name == "" {
		p.Name = p.Host + ":" + itoaN(p.Port)
	}
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.nodeDTO(p))
}

// handleNodeUpdate updates a manual node (partial).
func (s *Server) handleNodeUpdate(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if _, ok := body["allowedClientIds"]; ok && roleFromContext(r.Context()) != "" && roleFromContext(r.Context()) != store.RoleAdmin {
		writeError(w, 403, errors.New("exclusive client access requires an administrator"))
		return
	}
	previousHash := model.ConfigHashOf(p)
	if err := applyNodePatch(&p, body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.applyRelayPatch(r.Context(), &p, body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := p.ValidateRelay(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	p.ConfigHash = model.ConfigHashOf(p)
	if p.ConfigHash != previousHash {
		p.UserManaged = true
		invalidateNodeHealth(&p)
	}
	if newID := model.ProxyIdentity(p); newID != p.ID {
		if _, err := s.store.Get(r.Context(), newID); err == nil {
			writeError(w, http.StatusConflict, errors.New("another node already uses this configuration"))
			return
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		// Non-destructive migration: upsert the new key FIRST so a failed Save
		// leaves the old row intact (the old order deleted first, so a failed
		// Save destroyed the node), then drop the stale row. Sticky leases and
		// latency samples keyed by the old ID are orphaned by the rename — they
		// are intentionally not migrated here.
		oldID := p.ID
		p.ID = newID
		if err := s.store.Save(r.Context(), p); err != nil {
			p.ID = oldID
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if err := s.store.Delete(r.Context(), oldID); err != nil && !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if s.metrics != nil {
			// Per-node metrics are keyed by ID and the old ID is never written
			// again; drop its orphaned counters rather than leak them.
			s.metrics.RemoveNode(oldID)
		}
		writeJSON(w, http.StatusOK, s.nodeDTO(p))
		return
	}
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodeDelete removes a node (204).
func (s *Server) handleNodeDelete(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	id := chi.URLParam(r, "id")
	p, err := s.store.Get(r.Context(), id)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	if p.Retained {
		writeError(w, http.StatusConflict, errors.New("node is retained; remove retention before deleting"))
		return
	}
	if err := s.store.Delete(r.Context(), id); err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	if s.metrics != nil {
		s.metrics.RemoveNode(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleNodeProbe probes a single node live by running the checker on it,
// persisting the updated state, and returning the measured result. When no
// checker is wired (tests / dev without one) it falls back to the last-known
// state so the endpoint still responds.
func (s *Server) handleNodeProbe(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	if s.checker == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"latency": p.LatencyMs,
			"healthy": p.Alive,
			"error":   p.LatestError,
		})
		return
	}
	checked := s.checker.Check(r.Context(), []model.Proxy{p})
	if len(checked) != 1 {
		writeError(w, http.StatusRequestTimeout, errors.New("probe did not complete"))
		return
	}
	p = checked[0]
	if p.CheckSkipped == "" && p.LastCheck.IsZero() {
		p.LastCheck = s.nowT()
	}
	// Re-read the current record before persisting: a probe can take seconds and
	// an operator may have disabled, re-configured or DELETED the node meanwhile.
	// Saving the pre-probe snapshot wholesale would undo those edits and
	// resurrect a deleted node. A deleted node (ErrNotFound) is not re-created;
	// a changed config invalidates the stale probe result; otherwise only the
	// health fields are merged onto the current record. persistProbe holds the
	// shared nodeWriteGuard across this read-modify-write so two probes — and the
	// scheduler's saveFetched/persistCheckedBatch — cannot interleave.
	p, err = s.persistProbe(r.Context(), p)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, nodeProbeResponse(p))
}

// persistProbe merges health under the shared node lock; deleted or changed nodes reject stale results.
func (s *Server) persistProbe(ctx context.Context, p model.Proxy) (model.Proxy, error) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	cur, gerr := s.store.Get(ctx, p.ID)
	switch {
	case errors.Is(gerr, store.ErrNotFound):
		return p, store.ErrNotFound
	case gerr != nil:
		return p, gerr
	case !nodeConfigMatches(cur, p):
		return cur, errStaleProbe
	}
	if p.CheckSkipped != "" {
		if cur.MergeSkippedCheck(p) {
			if err := s.store.Save(ctx, cur); err != nil {
				return p, err
			}
		}
		if p.CheckSkipped == "engine_unavailable" {
			return cur, proxydial.ErrEngineUnavailable
		}
		return cur, fmt.Errorf("%w: %s; %s", errCheckSkipped, p.CheckSkipped, p.CheckBlockError())
	}
	if cur.Observation != nil && cur.Observation.CheckedAt.After(p.LastCheck) {
		return cur, errStaleProbe
	}
	merged := mergeProbeInto(cur, p)
	if merged.Alive && s.checker != nil {
		s.checker.ScoreQuality(ctx, &merged)
	}
	if !cur.LastCheck.After(p.LastCheck) {
		s.cfgMu.RLock()
		interval := time.Duration(s.cfg.Scheduler.CheckIntervalS) * time.Second
		s.cfgMu.RUnlock()
		merged.ScheduleNextCheck(interval)
	}
	if err := s.store.Save(ctx, merged); err != nil {
		return p, err
	}
	if s.metrics != nil && cur.AutoBlacklisted && !merged.AutoBlacklisted && merged.Status == model.StatusHealthy {
		s.metrics.ResetFailStreak(cur.ID)
	}
	return merged, nil
}

// nodeConfigMatches reports whether two proxies carry the same config-semantic
// fingerprint (host/port/username/password/transport), so a probe result for one
// config is not applied to a record that has since been re-configured.
func nodeConfigMatches(a, b model.Proxy) bool { return model.ConfigHashOf(a) == model.ConfigHashOf(b) }

// mergeProbeInto copies the checker-owned health fields of probed onto the
// current record cur, preserving operator/config-owned fields and re-deriving
// Status so an operator disable survives while a blacklisted node still
// auto-recovers on a successful probe.
func mergeProbeInto(cur, probed model.Proxy) model.Proxy {
	if cur.LastCheck.After(probed.LastCheck) || cur.Observation != nil && cur.Observation.CheckedAt.After(probed.LastCheck) {
		return cur
	}
	cur.Observation = probed.Observation
	cur.Scenarios = probed.Scenarios
	cur.AnonymityValidUntil = probed.AnonymityValidUntil
	cur.RecordStability(probed.LastCheck, probed.Alive)
	cur.Alive = probed.Alive
	cur.HealthExpiresAt = probed.HealthExpiresAt
	cur.NextCheckAt = probed.NextCheckAt
	cur.LatencyMs = probed.LatencyMs
	cur.SpeedKBps = probed.SpeedKBps
	cur.Anonymity = probed.Anonymity
	cur.AnonymityEvidence = probed.AnonymityEvidence
	cur.LastCheck = probed.LastCheck
	if probed.LastSeen.After(cur.LastSeen) {
		cur.LastSeen = probed.LastSeen
	}
	if probed.Alive {
		cur.SuccessCount++
		if probed.LastCheck.After(cur.LastSuccessAt) {
			cur.LastSuccessAt = probed.LastCheck
		}
		cur.ProbeFailureStreak = 0
		cur.ProbeFailureSince = time.Time{}
	} else {
		cur.FailureCount++
		if probed.LastCheck.After(cur.LastFailureAt) {
			cur.LastFailureAt = probed.LastCheck
		}
		cur.ProbeFailureStreak++
		if cur.ProbeFailureSince.IsZero() {
			cur.ProbeFailureSince = cur.LastCheck
		}
	}
	cur.LatestError = probed.LatestError
	cur.Country = probed.Country
	cur.CountryName = probed.CountryName
	cur.Region = probed.Region
	cur.EgressIP = probed.EgressIP
	cur.IPQualityScore = probed.IPQualityScore
	cur.IPQualityType = probed.IPQualityType
	cur.IPQualityStatus = probed.IPQualityStatus
	cur.ASN = probed.ASN
	cur.ASOrg = probed.ASOrg
	if !cur.Enabled {
		cur.Status = model.StatusDisabled
	} else {
		cur.Status = deriveProbeStatus(cur)
		if cur.Status == model.StatusHealthy {
			cur.AutoBlacklisted = false
			cur.QuarantinedUntil = time.Time{}
		}
	}
	return cur
}

// nodeProbeResponse builds the /api/nodes/{id}/probe JSON body.
func nodeProbeResponse(p model.Proxy) map[string]any {
	return map[string]any{
		"latency":     p.LatencyMs,
		"healthy":     p.Alive,
		"error":       p.LatestError,
		"country":     p.CountryName,
		"countryCode": p.Country,
		"region":      regionOr(p),
	}
}

// handleNodeBlacklist marks a node blacklisted.
func (s *Server) handleNodeBlacklist(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	p.Status = model.StatusBlacklisted
	p.AutoBlacklisted = false
	p.QuarantinedUntil = time.Time{}
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodeEnable re-enables a node. Clearing the blacklist here (rather than
// preserving it) is what lets an operator recover a node that was auto- or
// manually blacklisted: an explicit "enable" is an instruction to rejoin the
// pool, so we drop the blacklist marker (status -> "") and, critically, reset
// the metrics fail streak. Without the streak reset the entry listener's
// auto-blacklist would re-blacklist the node on its very next failure, since
// the streak counter survived the enable and is already at/past the threshold.
func (s *Server) handleNodeEnable(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	p.Enabled = true
	p.AutoBlacklisted = false
	p.QuarantinedUntil = time.Time{}
	p.NextCheckAt = time.Time{}
	p.ProbeFailureStreak = 0
	p.ProbeFailureSince = time.Time{}
	p.Status = "" // clear blacklist/disabled so the next probe re-derives.
	if s.metrics != nil {
		s.metrics.ResetFailStreak(p.ID)
	}
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodeDisable disables a node.
func (s *Server) handleNodeDisable(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	p.Enabled = false
	p.Status = model.StatusDisabled
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodesBulk applies an action to a set of node ids.
func (s *Server) handleNodesBulk(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs    []string `json:"ids"`
		Action string   `json:"action"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(body.IDs) > maxBulkNodes {
		writeError(w, http.StatusBadRequest, fmt.Errorf("too many ids (max %d)", maxBulkNodes))
		return
	}
	switch body.Action {
	case "probe", "blacklist", "enable", "disable", "remove", "pin", "unpin", "retain", "unretain":
	default:
		writeError(w, http.StatusBadRequest, errors.New("unknown action"))
		return
	}
	if body.Action == "probe" && s.checker != nil {
		affected, failures := s.bulkProbe(r.Context(), body.IDs)
		writeJSON(w, http.StatusOK, map[string]any{"affected": affected, "errors": failures})
		return
	}
	affected := 0
	failures := make([]map[string]string, 0)
	seen := make(map[string]bool)
	for _, id := range body.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		err := func() error {
			switch body.Action {
			case "remove":
				s.nodeWriteGuard.Lock()
				defer s.nodeWriteGuard.Unlock()
				p, err := s.store.Get(r.Context(), id)
				if err != nil {
					return err
				}
				if p.Retained {
					return errors.New("node is retained; remove retention before deleting")
				}
				if err := s.store.Delete(r.Context(), id); err != nil {
					return err
				}
				if s.metrics != nil {
					s.metrics.RemoveNode(id)
				}
				return nil
			case "blacklist", "enable", "disable", "pin", "unpin", "retain", "unretain":
				return s.bulkSetState(r.Context(), id, body.Action)
			case "probe":
				_, err := s.store.Get(r.Context(), id)
				return err
			}
			return nil
		}()
		if err != nil {
			failures = append(failures, map[string]string{"id": id, "error": err.Error()})
		} else {
			affected++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"affected": affected, "errors": failures})
}

func (s *Server) bulkProbe(ctx context.Context, ids []string) (int, []map[string]string) {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	results := make(map[string]error, len(ids))
	proxies := make([]model.Proxy, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
		if err := ctx.Err(); err != nil {
			results[id] = err
			continue
		}
		p, err := s.store.Get(ctx, id)
		if err != nil {
			results[id] = err
			continue
		}
		proxies = append(proxies, p)
	}
	// The checker owns concurrency; completed nodes are persisted without waiting for slow peers.
	s.checker.CheckWithProgress(ctx, proxies, func(batch []model.Proxy) error {
		for _, p := range batch {
			if p.CheckSkipped == "" && p.LastCheck.IsZero() {
				p.LastCheck = s.nowT()
			}
			_, results[p.ID] = s.persistProbe(ctx, p)
		}
		return ctx.Err()
	}, 1)
	affected := 0
	failures := make([]map[string]string, 0)
	for _, id := range unique {
		err, completed := results[id]
		if !completed {
			err = ctx.Err()
			if err == nil {
				err = errors.New("probe did not complete")
			}
		}
		if err != nil {
			failures = append(failures, map[string]string{"id": id, "error": err.Error()})
		} else {
			affected++
		}
	}
	return affected, failures
}

// deriveProbeStatus returns the lifecycle status for a freshly-probed node,
// preserving explicit blacklist/disable markers. Mirrors scheduler.deriveStatus
// without the "pending" carve-out (a probe is an explicit check).
func deriveProbeStatus(p model.Proxy) model.NodeStatus {
	switch p.Status {
	case model.StatusDisabled:
		return p.Status
	case model.StatusBlacklisted:
		if !p.AutoBlacklisted || !p.Alive || time.Now().Before(p.QuarantinedUntil) || p.LastCheck.Before(p.QuarantinedUntil) {
			return p.Status
		}
	}
	if !p.Alive {
		return model.StatusUnavailable
	}
	return model.StatusHealthy
}

// handleNodesRegions returns the contract region list.
func (s *Server) handleNodesRegions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, geo.Regions)
}

// --- helpers ---------------------------------------------------------------

// getNode fetches the node by :id URL param.
func (s *Server) getNode(r *http.Request) (model.Proxy, error) {
	id := chi.URLParam(r, "id")
	return s.store.Get(r.Context(), id)
}

// statusForErr maps a store error to an HTTP status.
func statusForErr(err error) int {
	if errors.Is(err, selection.ErrForbidden) {
		return http.StatusForbidden
	}
	if errors.Is(err, selection.ErrConflict) {
		return http.StatusConflict
	}
	if errors.Is(err, proxydial.ErrEngineUnavailable) {
		return http.StatusServiceUnavailable
	}
	if errors.Is(err, errImportBatchGone) {
		return http.StatusGone
	}
	if errors.Is(err, errStaleProbe) || errors.Is(err, errCheckSkipped) {
		return http.StatusConflict
	}
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// schemeFromProtocol maps a contract protocol label to the model scheme.
func schemeFromProtocol(p string) string {
	switch strings.ToLower(p) {
	case "":
		return ""
	case "http":
		return model.SchemeHTTP
	case "https":
		return model.SchemeHTTPS
	case "socks5":
		return model.SchemeSocks5
	case "socks4":
		return model.SchemeSocks4
	case "ss":
		return model.SchemeSS
	case "vmess":
		return model.SchemeVMess
	case "trojan":
		return model.SchemeTrojan
	case "vless":
		return model.SchemeVLESS
	case "tuic":
		return model.SchemeTUIC
	case "hysteria2", "hy2":
		return model.SchemeHysteria2
	case "anytls":
		return model.SchemeAnyTLS
	}
	return ""
}

// sortNodes sorts the slice per the sort/dir query params.
func sortNodes(ps []model.Proxy, sortKey, dir string) {
	asc := !strings.EqualFold(dir, "desc")
	less := func(i, j int) bool {
		a, b := ps[i], ps[j]
		var less bool
		switch sortKey {
		case "pinned":
			less = a.ID < b.ID
		case "name":
			less = a.DisplayName() < b.DisplayName()
		case "status":
			less = string(a.CurrentStatus()) < string(b.CurrentStatus())
		case "latency":
			less = a.LatencyMs < b.LatencyMs
		case "successRate":
			less = a.SuccessRate() < b.SuccessRate()
		case "country":
			less = a.Country < b.Country
		default:
			less = a.ID < b.ID
		}
		return less
	}
	sort.SliceStable(ps, less)
	if !asc {
		for i, j := 0, len(ps)-1; i < j; i, j = i+1, j-1 {
			ps[i], ps[j] = ps[j], ps[i]
		}
	}
	if sortKey == "pinned" {
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].Pinned && !ps[j].Pinned })
	}
}

// applyNodePatch merges a partial JSON patch into the proxy.
func applyNodePatch(p *model.Proxy, body map[string]any) error {
	if err := patchNodeMetadata(p, body); err != nil {
		return err
	}
	for _, key := range []string{"name", "host", "protocol", "username", "password", "country", "region"} {
		if value, present := body[key]; present {
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%s must be a string", key)
			}
		}
	}
	if value, present := body["enabled"]; present {
		if _, ok := value.(bool); !ok {
			return errors.New("enabled must be a boolean")
		}
	}
	if value, present := body["port"]; present {
		n, ok := value.(float64)
		if !ok || n != math.Trunc(n) || n < 1 || n > 65535 {
			return errors.New("port must be an integer between 1 and 65535")
		}
	}
	if v, ok := body["name"].(string); ok {
		p.Name = v
	}
	if v, ok := body["host"].(string); ok {
		p.Host = strings.TrimSpace(v)
	}
	if v, ok := body["port"].(float64); ok {
		p.Port = int(v)
	}
	if v, ok := body["protocol"].(string); ok {
		scheme := schemeFromProtocol(v)
		if scheme == "" {
			return errors.New("unknown node protocol")
		}
		p.Scheme = scheme
	}
	if v, ok := body["country"].(string); ok {
		p.Country = v
		p.Region = geo.RegionOf(v)
	}
	if v, ok := body["region"].(string); ok {
		p.Region = v
	}
	if v, ok := body["enabled"].(bool); ok {
		p.Enabled = v
	}
	if v, ok := body["username"].(string); ok {
		p.Username = v
	}
	if v, ok := body["password"].(string); ok {
		p.Password = v
	}
	return validateNodeAddress(*p)
}

func validateNodeAddress(p model.Proxy) error {
	if !knownSourceSchemes[p.Scheme] {
		return errors.New("unknown node protocol")
	}
	if p.Port < 1 || p.Port > 65535 {
		return errors.New("port must be an integer between 1 and 65535")
	}
	if p.Host == "" || strings.ContainsAny(p.Host, " \t\r\n/?#@[]") || (strings.Contains(p.Host, ":") && net.ParseIP(p.Host) == nil) {
		return errors.New("host must be a hostname or an IP address without a port")
	}
	return nil
}

func invalidateNodeHealth(p *model.Proxy) {
	status := model.StatusPending
	if !p.Enabled || p.Status == model.StatusDisabled {
		status = model.StatusDisabled
	} else if p.Status == model.StatusBlacklisted && !p.AutoBlacklisted {
		status = model.StatusBlacklisted
	}
	*p = model.Proxy{
		Pinned: p.Pinned, Retained: p.Retained, Asset: p.Asset, AllowedClientIDs: append([]string(nil), p.AllowedClientIDs...),
		ID: p.ID, ConfigHash: p.ConfigHash, Name: p.Name,
		Host: p.Host, Port: p.Port, Scheme: p.Scheme,
		Username: p.Username, Password: p.Password, Transport: p.Transport,
		Relays: p.Relays,
		Source: p.Source, SourceID: p.SourceID, Discoveries: p.Discoveries, UserManaged: p.UserManaged, Country: p.Country, CountryName: p.CountryName, Region: p.Region,
		Enabled: p.Enabled, Status: status, Tags: p.Tags,
		CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt,
	}
}

// orDefault returns s when non-empty, else def.
func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// itoaN is a tiny int->string helper.
func itoaN(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

var errStaleProbe = errors.New("node configuration changed during probe")
var errCheckSkipped = errors.New("check skipped; local checker could not measure proxy availability")

func (s *Server) bulkSetState(ctx context.Context, id, action string) error {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	p, err := s.store.Get(ctx, id)
	if err != nil {
		return err
	}
	switch action {
	case "pin", "unpin":
		p.Pinned = action == "pin"
	case "retain", "unretain":
		p.Retained = action == "retain"
	case "blacklist":
		p.Status = model.StatusBlacklisted
		p.AutoBlacklisted = false
		p.QuarantinedUntil = time.Time{}
	case "disable":
		p.Enabled = false
		p.Status = model.StatusDisabled
	case "enable":
		p.Enabled = true
		p.Status = ""
		p.AutoBlacklisted = false
		p.QuarantinedUntil = time.Time{}
		p.NextCheckAt = time.Time{}
		p.ProbeFailureStreak = 0
		p.ProbeFailureSince = time.Time{}
		if s.metrics != nil {
			s.metrics.ResetFailStreak(p.ID)
		}
	}
	return s.store.Save(ctx, p)
}
