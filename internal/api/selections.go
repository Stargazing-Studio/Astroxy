package api

import (
	"context"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/go-chi/chi/v5"
	"net/http"
	"strconv"
)

type resolvedSelectionKey struct{}

func (s *Server) selections() selection.Repository { return selection.Repository{Store: s.store} }

func selectionError(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	switch {
	case errors.Is(err, selection.ErrForbidden):
		code = http.StatusForbidden
	case errors.Is(err, selection.ErrConflict):
		code = http.StatusConflict
	case errors.Is(err, store.ErrNotFound):
		code = http.StatusNotFound
	}
	writeError(w, code, err)
}

func (s *Server) handleSelections(w http.ResponseWriter, r *http.Request) {
	rows, err := s.selections().List(r.Context(), userFromContext(r.Context()))
	if err != nil {
		writeError(w, 500, err)
		return
	}
	refs := map[string][]string{}
	s.cfgMu.RLock()
	for _, p := range s.cfg.Entry.Profiles {
		if p.SmartGroupID != "" {
			refs[p.SmartGroupID] = append(refs[p.SmartGroupID], p.Name)
		}
	}
	s.cfgMu.RUnlock()
	writeJSON(w, 200, map[string]any{"items": rows, "references": refs})
}

func (s *Server) handleSelectionSave(w http.ResponseWriter, r *http.Request) {
	var rec selection.Record
	if err := decodeJSON(r, &rec); err != nil {
		writeError(w, 400, err)
		return
	}
	rec.ID = chi.URLParam(r, "id")
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	rec, err := s.selections().Save(r.Context(), rec, userFromContext(r.Context()), roleFromContext(r.Context()) == store.RoleAdmin)
	if err != nil {
		selectionError(w, err)
		return
	}
	writeJSON(w, 200, rec)
}

func (s *Server) handleSelectionDelete(w http.ResponseWriter, r *http.Request) {
	version, err := strconv.ParseUint(r.URL.Query().Get("version"), 10, 64)
	if err != nil {
		writeError(w, 400, err)
		return
	}
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	id := chi.URLParam(r, "id")
	s.cfgMu.RLock()
	referenced := false
	for _, k := range s.cfg.Entry.APIKeys {
		if k.Policy != nil && k.Policy.GroupID == id {
			referenced = true
		}
	}
	for _, p := range s.cfg.Entry.Profiles {
		for _, k := range p.APIKeys {
			if k.Policy != nil && k.Policy.GroupID == id {
				referenced = true
			}
		}
		if p.SmartGroupID == id {
			referenced = true
		}
	}
	s.cfgMu.RUnlock()
	if referenced {
		selectionError(w, selection.ErrConflict)
		return
	}
	if err = s.selections().Delete(r.Context(), id, userFromContext(r.Context()), roleFromContext(r.Context()) == store.RoleAdmin, version); err != nil {
		selectionError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) handleSelectionPreview(w http.ResponseWriter, r *http.Request) {
	var spec model.SelectionSpec
	if err := decodeJSON(r, &spec); err != nil {
		writeError(w, 400, err)
		return
	}
	if err := spec.Validate(); err != nil {
		writeError(w, 400, err)
		return
	}
	nodes, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, 500, err)
		return
	}
	s.cfgMu.RLock()
	plans := append([]model.ScenarioTemplate(nil), s.cfg.Checker.Scenarios...)
	s.cfgMu.RUnlock()
	for i := range nodes {
		nodes[i].ScenarioView(plans, s.nowT())
	}
	nodes = filterCapabilityEngine(nodes, spec.Capability, s.engine)
	matched, err := selection.Evaluate(r.Context(), nodes, spec, s.probes(), false, s.nowT())
	if err != nil {
		writeCandidateError(w, err)
		return
	}
	items := []nodeDTO{}
	for _, p := range matched[:min(20, len(matched))] {
		d := s.nodeDTO(p)
		if spec.ProbeView != "" && spec.ProbeView != "local" {
			d = toNodeDTO(p)
			d.HealthView = spec.ProbeView
		}
		items = append(items, d)
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": len(matched), "excluded": len(nodes) - len(matched)})
}

func (s *Server) requestSelection(r *http.Request) (*selection.Record, error) {
	if rec, ok := r.Context().Value(resolvedSelectionKey{}).(*selection.Record); ok {
		return rec, nil
	}
	id := r.URL.Query().Get("selection_id")
	if id == "" {
		return nil, nil
	}
	rec, err := s.selections().Get(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if rec.Kind == "view" && (rec.Owner != userFromContext(r.Context()) || r.URL.Path == "/api/sub" || r.URL.Path == "/api/sub/merge") {
		return nil, selection.ErrForbidden
	}
	*r = *r.WithContext(context.WithValue(r.Context(), resolvedSelectionKey{}, &rec))
	return &rec, nil
}

func (s *Server) applySelection(r *http.Request, nodes []model.Proxy) ([]model.Proxy, error) {
	rec, err := s.requestSelection(r)
	if err != nil || rec == nil {
		return nodes, err
	}
	nodes = filterCapabilityEngine(nodes, rec.Spec.Capability, s.engine)
	return selection.Evaluate(r.Context(), nodes, rec.Spec, s.probes(), rec.Kind == "group", s.nowT())
}
