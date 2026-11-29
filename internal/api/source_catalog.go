package api

import (
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
)

func (s *Server) handleSourceCatalog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, config.SourceCatalog())
}
