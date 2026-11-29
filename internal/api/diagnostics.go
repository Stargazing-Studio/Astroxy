package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// --- Check (§6) ------------------------------------------------------------

// handleCheck starts a check run; an already-running one returns the same id.
func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	var id string
	var err error
	if batch := r.URL.Query().Get("batch"); batch != "" {
		ids, readErr := s.importBatches.get(batch, s.nowT())
		if readErr != nil {
			writeError(w, statusForErr(readErr), readErr)
			return
		}
		scoped, ok := s.sched.(interface {
			TriggerCheckNodes(context.Context, []string) (string, error)
		})
		if !ok {
			writeError(w, http.StatusServiceUnavailable, errors.New("selected node checks unavailable"))
			return
		}
		id, err = scoped.TriggerCheckNodes(r.Context(), ids)
	} else {
		id, err = s.sched.TriggerCheck(r.Context())
	}
	if err != nil && !errors.Is(err, scheduler.ErrAlreadyRunning) {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job_id": id})
}

// handleCheckActive reports the in-flight job and its live progress, or {} when
// idle. The fields mirror the contract (job_id, done, total, healthy,
// unhealthy). The scheduler tracks per-node completion and updates counters as
// batches persist, so this is real progress (also delivered over /api/ws as
// check.progress events).
func (s *Server) handleCheckActive(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("latest") == "true" && r.URL.Query().Get("job_id") == "" {
		if reporter, ok := s.sched.(interface {
			LatestCheck() (scheduler.CheckStatus, bool)
		}); ok {
			if result, found := reporter.LatestCheck(); found {
				writeJSON(w, http.StatusOK, result)
				return
			}
		}
	}
	if id := r.URL.Query().Get("job_id"); id != "" {
		if reporter, ok := s.sched.(interface {
			CheckJob(string) (scheduler.CheckStatus, bool)
		}); ok {
			if result, found := reporter.CheckJob(id); found {
				writeJSON(w, http.StatusOK, result)
				return
			}
		}
		writeError(w, http.StatusNotFound, errors.New("check result unavailable; the service may have restarted or a newer check has completed"))
		return
	}
	if reporter, ok := s.sched.(interface {
		LatestCheck() (scheduler.CheckStatus, bool)
	}); ok {
		if result, found := reporter.LatestCheck(); found && result.Running {
			writeJSON(w, http.StatusOK, result)
			return
		}
	}
	type progressReporter interface {
		Progress() (jobID string, done, total, healthy, unhealthy int)
	}
	if pr, ok := s.sched.(progressReporter); ok {
		jobID, done, total, healthy, unhealthy := pr.Progress()
		if jobID != "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"job_id":    jobID,
				"done":      done,
				"total":     total,
				"healthy":   healthy,
				"unhealthy": unhealthy,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// --- Events / Logs / Traffic (§7) ------------------------------------------

// healthEventDTO matches the HealthEvent shape.
type healthEventDTO struct {
	ID        string `json:"id"`
	NodeID    string `json:"nodeId"`
	NodeName  string `json:"nodeName"`
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   string `json:"message"`
}

// handleEvents returns recent node/pool events. The events are collected from
// the eventbus by an in-memory ring (see events.go) so the dashboard's recent-
// events feed reflects real fetch/check/node activity. Returns newest-first.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	limit := parseLimit(r, 50, 500)
	if s.events == nil {
		writeJSON(w, http.StatusOK, []healthEventDTO{})
		return
	}
	recs := s.events.list(limit)
	out := make([]healthEventDTO, 0, len(recs))
	for i := len(recs) - 1; i >= 0; i-- {
		out = append(out, toHealthEventDTO(recs[i]))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleLogs returns the ring-buffered log entries. `total` is the count of
// entries matching the level + search filters across the WHOLE buffer (not just
// the capped page returned in `items`), so the UI's pagination total stays
// stable as limit changes and reflects how many matching entries exist in
// total rather than how many fit on the current page.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	limit := parseLimit(r, 100, 1000)
	level := r.URL.Query().Get("level")
	search := r.URL.Query().Get("search")
	if s.logs == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "total": 0})
		return
	}
	entries := s.logs.List(1000, level, search)
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	filtered := entries[:0]
	for _, e := range entries {
		if after > 0 && e.ID <= after {
			continue
		}
		if q.Get("profile") != "" && e.Profile != q.Get("profile") || q.Get("proxy_id") != "" && e.ProxyID != q.Get("proxy_id") || q.Get("client_id") != "" && e.ClientID != q.Get("client_id") || q.Get("connection_id") != "" && e.ConnectionID != q.Get("connection_id") || q.Get("stage") != "" && e.Stage != q.Get("stage") || q.Get("target") != "" && !strings.Contains(strings.ToLower(e.Target), strings.ToLower(q.Get("target"))) {
			continue
		}
		if roleFromContext(r.Context()) == store.RoleViewer && e.ClientID != "" {
			e.ClientID = ""
			e.Actor = ""
			e.IP = ""
		}
		filtered = append(filtered, e)
	}
	total := len(filtered)
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": filtered, "total": total, "dropped": s.logs.Dropped()})
}

// trafficBucketDTO matches the /api/traffic sample shape.
type trafficBucketDTO struct {
	Timestamp string `json:"timestamp"`
	Upload    uint64 `json:"upload"`
	Download  uint64 `json:"download"`
}

// handleTraffic returns the per-hour traffic series.
func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours <= 0 {
		hours = 24
	}
	hours = min(hours, 168)
	if s.metrics == nil {
		writeJSON(w, http.StatusOK, []trafficBucketDTO{})
		return
	}
	buckets := s.metrics.TrafficSeries(hours)
	out := make([]trafficBucketDTO, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, trafficBucketDTO{Timestamp: b.Timestamp.UTC().Format("2006-01-02T15:04:05Z"), Upload: b.Upload, Download: b.Download})
	}
	writeJSON(w, http.StatusOK, out)
}

// --- Diagnostics (§7) -------------------------------------------------------

// handleDiagProblematic ranks nodes with recorded probe failures.
func (s *Server) handleDiagProblematic(w http.ResponseWriter, r *http.Request) {
	limit := parseLimit(r, 5, 500)
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	failed := ps[:0]
	for _, p := range ps {
		if p.FailureCount > 0 {
			failed = append(failed, p)
		}
	}
	ps = failed
	sort.SliceStable(ps, func(i, j int) bool {
		return ps[i].SuccessRate() < ps[j].SuccessRate()
	})
	out := make([]nodeDTO, 0, limit)
	for i, p := range ps {
		if i >= limit {
			break
		}
		out = append(out, s.nodeDTO(p))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleDiagTopTraffic returns nodes sorted by download total.
func (s *Server) handleDiagTopTraffic(w http.ResponseWriter, r *http.Request) {
	limit := parseLimit(r, 5, 500)
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	downloads := make(map[string]uint64)
	if s.metrics != nil {
		for _, snapshot := range s.metrics.AllSnapshots() {
			downloads[snapshot.ID] = snapshot.Download
		}
	}
	sort.SliceStable(ps, func(i, j int) bool {
		return ps[i].DownloadTotal+downloads[ps[i].ID] > ps[j].DownloadTotal+downloads[ps[j].ID]
	})
	out := make([]nodeDTO, 0, limit)
	for i, p := range ps {
		if i >= limit {
			break
		}
		out = append(out, s.nodeDTO(p))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleDiagErrorDist aggregates latestError into the contract categories.
func (s *Server) handleDiagErrorDist(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	counts := map[string]int{
		"Connection Timeout": 0,
		"Connection Refused": 0,
		"SSL Error":          0,
		"DNS Resolution":     0,
		"Other":              0,
	}
	for _, p := range ps {
		failure := p.LatestCheckError()
		if failure == "" || p.CheckBlockReason() != "" || !proxydial.Probeable(p) && !proxydial.SupportedBy(s.engine, p) {
			continue
		}
		counts[categorizeError(failure)]++
	}
	out := make([]map[string]any, 0, len(counts))
	for _, k := range []string{"Connection Timeout", "Connection Refused", "SSL Error", "DNS Resolution", "Other"} {
		out = append(out, map[string]any{"type": k, "count": counts[k]})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleDiagLatencyDist buckets nodes by latency.
func (s *Server) handleDiagLatencyDist(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	bands := []struct {
		label string
		min   int
		max   int // exclusive; 0 = unbounded
	}{
		{"0-50", 0, 50},
		{"50-100", 50, 100},
		{"100-150", 100, 150},
		{"150-200", 150, 200},
		{"200+", 200, 0},
	}
	counts := make([]int, len(bands))
	for _, p := range ps {
		if p.LatencyMs <= 0 || p.LastCheck.IsZero() {
			continue
		}
		for i, b := range bands {
			if p.LatencyMs >= b.min && (b.max == 0 || p.LatencyMs < b.max) {
				counts[i]++
				break
			}
		}
	}
	out := make([]map[string]any, 0, len(bands))
	for i, b := range bands {
		out = append(out, map[string]any{"range": b.label, "count": counts[i]})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleDiagReconnect is a no-op marker used by the UI.
func (s *Server) handleDiagReconnect(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- helpers ---------------------------------------------------------------

// parseLimit parses the limit query param with a default and max.
func parseLimit(r *http.Request, def, max int) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 {
		n = def
	}
	if n > max {
		n = max
	}
	return n
}

// categorizeError maps an error string to a contract category.
func categorizeError(s string) string {
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "timeout") || strings.Contains(low, "timed out") || strings.Contains(low, "deadline exceeded"):
		return "Connection Timeout"
	case strings.Contains(low, "refused"):
		return "Connection Refused"
	case strings.Contains(low, "ssl") || strings.Contains(low, "tls") || strings.Contains(low, "x509") || strings.Contains(low, "certificate"):
		return "SSL Error"
	case strings.Contains(low, "dns") || strings.Contains(low, "resolve") || strings.Contains(low, "lookup") || strings.Contains(low, "getaddrinfo"):
		return "DNS Resolution"
	}
	return "Other"
}
