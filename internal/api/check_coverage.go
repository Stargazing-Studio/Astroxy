package api

import (
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type checkCoverage struct {
	Total       int `json:"total"`
	Healthy     int `json:"healthy"`
	Failed      int `json:"failed"`
	Pending     int `json:"pending"`
	Expired     int `json:"expired"`
	Unsupported int `json:"unsupported"`
	Blocked     int `json:"blocked"`
	Disabled    int `json:"disabled"`
	Blacklisted int `json:"blacklisted"`
}

func (s *Server) handleCheckCoverage(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := checkCoverage{Total: len(nodes)}
	now := s.nowT()
	for _, p := range nodes {
		switch {
		case !p.Enabled || p.Status == model.StatusDisabled:
			out.Disabled++
		case p.Status == model.StatusBlacklisted:
			out.Blacklisted++
		case !proxydial.Probeable(p) && !proxydial.SupportedBy(s.engine, p):
			out.Unsupported++
		case p.CheckBlockReason() != "":
			out.Blocked++
		case p.LastCheck.IsZero():
			out.Pending++
		case p.HealthFresh(now):
			out.Healthy++
		case p.Alive:
			out.Expired++
		default:
			out.Failed++
		}
	}
	writeJSON(w, http.StatusOK, out)
}
