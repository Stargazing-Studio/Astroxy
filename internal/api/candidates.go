package api

import (
	"errors"
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/subgrant"
)

var errProbeViewOptions = errors.New("probe_view requires healthy, active nodes; omit alive=false and include_inactive")

func writeCandidateError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, selection.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, probe.ErrDisabled), errors.Is(err, errProbeViewOptions), errors.Is(err, errExitSelection):
		status = http.StatusBadRequest
	}
	writeError(w, status, err)
}

type candidateOptions struct {
	Filter          store.Filter
	AliveOnly       bool
	IncludeInactive bool
	Format          string
	Group           string
	Tier            string
}

func probeView(r *http.Request) string {
	id := r.URL.Query().Get("probe_view")
	if id == "" || id == "local" {
		if rec, ok := r.Context().Value(resolvedSelectionKey{}).(*selection.Record); ok && rec.Spec.ProbeView != "" {
			id = rec.Spec.ProbeView
		}
	}
	if id == "local" {
		return ""
	}
	return id
}

func (s *Server) scenarioNames(r *http.Request) ([]string, error) {
	if id := probeView(r); id != "" {
		return s.probes().ScenarioNames(r.Context(), id)
	}
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	names := []string{}
	for _, plan := range s.cfg.Checker.Scenarios {
		names = append(names, plan.Name)
	}
	return names, nil
}

func (s *Server) candidates(r *http.Request, opts candidateOptions) ([]model.Proxy, error) {
	rec, err := s.requestSelection(r)
	if err != nil {
		return nil, err
	}
	unique, unknown, err := exitSelection(r.URL.Query())
	if err != nil {
		return nil, err
	}
	f := opts.Filter
	view := probeView(r)
	if rec != nil && rec.Spec.ProbeView != "" && rec.Spec.ProbeView != "local" {
		if view != "" && view != rec.Spec.ProbeView {
			return nil, errProbeViewOptions
		}
		view = rec.Spec.ProbeView
	}
	f.Anonymity = ""
	if view != "" {
		if !opts.AliveOnly || opts.IncludeInactive {
			return nil, errProbeViewOptions
		}
		f.Alive, f.Status, f.Tier, f.Anonymity = nil, "", "", ""
		f.Country, f.Region = "", ""
	}
	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		return nil, err
	}
	if view != "" {
		ps, err = s.probes().HealthyView(r.Context(), ps, view)
		if err != nil {
			return nil, err
		}
		filtered := ps[:0]
		for _, p := range ps {
			if opts.Filter.Matches(p) {
				filtered = append(filtered, p)
			}
		}
		ps = filtered
	} else {
		s.cfgMu.RLock()
		plans := append([]model.ScenarioTemplate(nil), s.cfg.Checker.Scenarios...)
		s.cfgMu.RUnlock()
		for i := range ps {
			ps[i].ScenarioView(plans, s.nowT())
		}
		filtered := ps[:0]
		for _, p := range ps {
			if opts.Filter.Matches(p) {
				filtered = append(filtered, p)
			}
		}
		ps = filtered
	}
	if scenario := r.URL.Query().Get("scenario"); scenario != "" {
		filtered := ps[:0]
		for _, p := range ps {
			if p.HasScenario(scenario, s.nowT()) {
				filtered = append(filtered, p)
			}
		}
		ps = filtered
	}
	if rec != nil {
		ps = filterCapabilityEngine(ps, rec.Spec.Capability, s.engine)
		spec := rec.Spec
		spec.ProbeView = ""
		ps, err = selection.Evaluate(r.Context(), ps, spec, s.probes(), rec.Kind == "group", s.nowT())
		if err != nil {
			return nil, err
		}
	}
	if grant, ok := r.Context().Value(grantContextKey{}).(subgrant.Grant); ok {
		spec := grant.Spec
		spec.ProbeView = ""
		ps = filterCapabilityEngine(ps, spec.Capability, s.engine)
		ps, err = selection.Evaluate(r.Context(), ps, spec, s.probes(), true, s.nowT())
		if err != nil {
			return nil, err
		}
	}
	ps, err = s.clientCandidates(r, ps)
	if err != nil {
		return nil, err
	}
	if !opts.IncludeInactive {
		ps = excludeInactive(ps)
	}
	if opts.AliveOnly {
		ps = freshNodes(ps, s.nowT())
	}
	if opts.Group != "" {
		ps = filterByGroup(ps, opts.Group)
	}
	if opts.Tier != "" {
		ps = filterByTier(ps, opts.Tier)
	}
	format := opts.Format
	if format == "json" {
		format = "clash"
	}
	ps = renderableNodes(ps, format)
	if unique {
		sortProxies(ps, r.URL.Query().Get("sort"))
		ps = distinctExits(ps, unknown)
	}
	return ps, nil
}
