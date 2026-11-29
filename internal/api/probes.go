package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
	"github.com/go-chi/chi/v5"
)

func (s *Server) probes() *probe.Service {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	var grace time.Duration
	if s.cfg.Scheduler.Cleanup != nil {
		grace = time.Duration(s.cfg.Scheduler.Cleanup.OfflineGraceS) * time.Second
	}
	return &probe.Service{Store: s.store, Now: s.nowT, OfflineCleanupGrace: grace, Parameters: probe.Parameters{Scenarios: append([]model.ScenarioTemplate(nil), s.cfg.Checker.Scenarios...), CheckTargets: append([]model.ProbeTarget(nil), s.cfg.Checker.Targets...), Targets: append([]string{s.cfg.Checker.SpeedtestURL}, s.cfg.Checker.SpeedtestFallbacks...), EchoURLs: append([]string(nil), s.cfg.Checker.EgressEchoURLs...)}}
}

func (s *Server) handleProbeMatrix(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("format") == "plain" {
		s.nodeWriteGuard.Lock()
		defer s.nodeWriteGuard.Unlock()
	}
	agents, rows, err := s.probes().QueryMatrix(r.Context(), probe.ResultQuery{NodeID: q.Get("node_id"), Summary: q.Get("summary") == "true" && q.Get("format") != "json"})
	if err != nil {
		writeError(w, 500, err)
		return
	}
	filtered, err := filterProbeMatrix(rows, agents, q)
	if err != nil {
		writeError(w, 400, err)
		return
	}
	if q.Get("format") == "plain" {
		selected := q.Get("export_agent")
		if selected == "" || selected != q.Get("agent_a") && selected != q.Get("agent_b") {
			writeError(w, 400, errors.New("select a filtered probe for export"))
			return
		}
		ids := []string{}
		for _, row := range filtered {
			if row.Results[selected].State == "healthy" {
				ids = append(ids, row.NodeID)
			}
		}
		s.writeProbeURIs(w, r, ids)
		return
	}
	if q.Get("format") == "json" {
		w.Header().Set("Content-Disposition", `attachment; filename="probe-matrix.json"`)
		writeJSON(w, 200, filtered)
		return
	}
	total := len(filtered)
	page, size := parsePage(q.Get("page"), q.Get("size"))
	start := total
	if page-1 <= total/size {
		start = min((page-1)*size, total)
	}
	writeJSON(w, 200, map[string]any{"agents": agents, "items": filtered[start:min(start+size, total)], "total": total, "coverage": probe.MatrixCoverage(agents, filtered)})
}

func (s *Server) writeProbeURIs(w http.ResponseWriter, r *http.Request, ids []string) {
	nodes, err := store.GetMany(r.Context(), s.store, ids)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	links := []string{}
	for _, id := range ids {
		if p, ok := nodes[id]; ok {
			if link, ok := sub.URI(p); ok {
				links = append(links, link)
			}
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="probe-usable-proxies.txt"`)
	_, _ = w.Write([]byte(strings.Join(links, "\n")))
}

func probeError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, probe.ErrDisabled):
		status = http.StatusForbidden
	case errors.Is(err, probe.ErrUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, probe.ErrBusy), errors.Is(err, probe.ErrLease), errors.Is(err, probe.ErrSourceIP):
		status = http.StatusConflict
	}
	writeError(w, status, err)
}
func (s *Server) handleProbes(w http.ResponseWriter, r *http.Request) {
	agents, err := s.probes().List(r.Context())
	if err != nil {
		writeError(w, 500, err)
		return
	}
	writeJSON(w, 200, agents)
}
func (s *Server) handleProbeCreate(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	var a probe.Agent
	if err := decodeJSON(r, &a); err != nil {
		probeError(w, err)
		return
	}
	a, token, err := s.probes().Create(r.Context(), a)
	if err != nil {
		probeError(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"agent": a, "token": token, "config": a.Deployment(token)})
}
func (s *Server) handleProbeUpdate(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	var a probe.Agent
	if err := decodeJSON(r, &a); err != nil {
		probeError(w, err)
		return
	}
	if err := s.probes().Update(r.Context(), chi.URLParam(r, "id"), a); err != nil {
		probeError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) handleProbeDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.probes().Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		probeError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) handleProbeRotate(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.probes().RotateConfig(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		probeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"token": cfg.Token, "config": cfg})
}
func (s *Server) handleProbeStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeIDs []string `json:"node_ids"`
	}
	if err := decodeJSON(r, &body); err != nil {
		probeError(w, err)
		return
	}
	run, err := s.probes().Start(r.Context(), chi.URLParam(r, "id"), body.NodeIDs)
	if err != nil {
		probeError(w, err)
		return
	}
	writeJSON(w, 202, run)
}
func (s *Server) handleProbeCancel(w http.ResponseWriter, r *http.Request) {
	if err := s.probes().Cancel(r.Context(), chi.URLParam(r, "id")); err != nil {
		probeError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) handleProbeResults(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.URL.Query().Get("format") == "plain" {
		s.nodeWriteGuard.Lock()
		defer s.nodeWriteGuard.Unlock()
	}
	rows, err := s.probes().QueryResults(r.Context(), chi.URLParam(r, "id"), probe.ResultQuery{NodeID: q.Get("node_id"), Summary: q.Get("summary") == "true" && q.Get("format") != "json"})
	if err != nil {
		probeError(w, err)
		return
	}
	filtered := []probe.Result{}
	coverage := probe.Coverage{}
	for _, row := range rows {
		if probeResultMatches(row, q) {
			filtered = append(filtered, row)
			coverage.Add(row.State)
		}
	}
	if q.Get("format") == "plain" {
		ids := []string{}
		for _, row := range filtered {
			if row.State == "healthy" {
				ids = append(ids, row.NodeID)
			}
		}
		s.writeProbeURIs(w, r, ids)
		return
	}
	if q.Get("format") == "json" {
		w.Header().Set("Content-Disposition", `attachment; filename="probe-results.json"`)
		writeJSON(w, 200, filtered)
		return
	}
	total := len(filtered)
	page, size := parsePage(q.Get("page"), q.Get("size"))
	start := total
	if page-1 <= total/size {
		start = min((page-1)*size, total)
	}
	writeJSON(w, 200, map[string]any{"items": filtered[start:min(start+size, total)], "total": total, "coverage": coverage})
}

func workerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return ""
	}
	return strings.TrimPrefix(header, "Bearer ")
}

func (s *Server) handleProbeSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.probes().Settings(r.Context(), chi.URLParam(r, "id"), workerToken(r))
	if err != nil {
		probeError(w, err)
		return
	}
	writeJSON(w, 200, settings)
}
func (s *Server) handleProbeHeartbeat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SourceIP string `json:"source_ip"`
	}
	if err := decodeJSON(r, &body); err != nil {
		probeError(w, err)
		return
	}
	if err := s.probes().Heartbeat(r.Context(), chi.URLParam(r, "id"), workerToken(r), body.SourceIP, auth.ClientIPFromRequest(r)); err != nil {
		probeError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) handleProbeClaim(w http.ResponseWriter, r *http.Request) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	assignment, err := s.probes().Claim(r.Context(), chi.URLParam(r, "id"), workerToken(r))
	if err != nil {
		probeError(w, err)
		return
	}
	writeJSON(w, 200, assignment)
}
func (s *Server) handleProbeReport(w http.ResponseWriter, r *http.Request) {
	var report probe.Report
	// 8 nodes × 32 steps, including worst-case JSON escaping of bounded fields.
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&report); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, errors.New("probe report exceeds 8 MiB"))
			return
		}
		probeError(w, err)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, errors.New("probe report exceeds 8 MiB"))
			return
		}
		writeError(w, http.StatusBadRequest, errors.New("expected one probe report"))
		return
	}
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	if err := s.probes().Report(r.Context(), chi.URLParam(r, "id"), workerToken(r), report); err != nil {
		probeError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) ProbeViewProjector() *probe.Service { return s.probes() }
