package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/alerts"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func (s *Server) RunAlerts(ctx context.Context) {
	s.alertMonitor.Run(ctx, func(ctx context.Context) (alerts.Snapshot, error) {
		var snapshot alerts.Snapshot
		var err error
		snapshot.Nodes, err = s.store.List(ctx, store.Filter{})
		if err != nil {
			return snapshot, err
		}
		sources, err := s.store.ListSources(ctx)
		if err != nil {
			return snapshot, err
		}
		for _, src := range sources {
			snapshot.Sources = append(snapshot.Sources, alerts.Source{ID: src.ID, Failures: src.ConsecutiveErrors, Enabled: src.Enabled})
		}
		probes, err := s.probes().List(ctx)
		if err != nil {
			return snapshot, err
		}
		for _, p := range probes {
			snapshot.Probes = append(snapshot.Probes, alerts.Probe{ID: p.ID, LastSeen: p.LastSeen, EnabledSince: p.EnabledSince, Enabled: p.Enabled})
		}
		return snapshot, nil
	})
}

func (s *Server) handleAlertStatus(w http.ResponseWriter, r *http.Request) {
	if roleFromContext(r.Context()) != store.RoleAdmin {
		writeError(w, http.StatusForbidden, errors.New("only administrators can read alert delivery status"))
		return
	}
	items, err := s.alertMonitor.Status()
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "error": err})
}
