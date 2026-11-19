package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"net/http"
)

func (s *Server) handleCleanupStatus(w http.ResponseWriter, r *http.Request) {
	if runner, ok := s.sched.(interface {
		CleanupStatus() scheduler.CleanupStatus
	}); ok {
		writeJSON(w, http.StatusOK, runner.CleanupStatus())
		return
	}
	writeJSON(w, http.StatusOK, scheduler.CleanupStatus{})
}
