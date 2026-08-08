package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// sourceCreateBody is the POST /api/sources body.
type sourceCreateBody struct {
	Name           string `json:"name"`
	URL            string `json:"url"`
	Format         string `json:"format"`
	Type           string `json:"type"`
	RefreshInterval string `json:"refreshInterval"`
	Enabled        *bool  `json:"enabled"`
}

// handleSourcesList returns all sources.
func (s *Server) handleSourcesList(w http.ResponseWriter, r *http.Request) {
	srcs, err := s.store.ListSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]sourceDTO, 0, len(srcs))
	for _, src := range srcs {
		out = append(out, toSourceDTO(src))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSourceCreate creates a source record (201).
func (s *Server) handleSourceCreate(w http.ResponseWriter, r *http.Request) {
	var body sourceCreateBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, errors.New("name required"))
		return
	}
	src := store.Source{
		ID:              store.SourceID(body.Name, body.URL),
		Name:            body.Name,
		URL:             body.URL,
		Type:            orDefault(body.Type, "subscription"),
		Format:          orDefault(body.Format, "auto"),
		Enabled:         true,
		RefreshInterval: orDefault(body.RefreshInterval, "6h"),
	}
	if body.Enabled != nil {
		src.Enabled = *body.Enabled
	}
	if err := s.store.SaveSource(r.Context(), src); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, toSourceDTO(src))
}

// handleSourceUpdate updates a source (partial).
func (s *Server) handleSourceUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	src, err := s.store.GetSource(r.Context(), id)
	if err != nil {
		writeError(w, statusForSourceErr(err), err)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if v, ok := body["name"].(string); ok {
		src.Name = v
	}
	if v, ok := body["url"].(string); ok {
		src.URL = v
	}
	if v, ok := body["format"].(string); ok {
		src.Format = v
	}
	if v, ok := body["refreshInterval"].(string); ok {
		src.RefreshInterval = v
	}
	if v, ok := body["enabled"].(bool); ok {
		src.Enabled = v
	}
	if err := s.store.SaveSource(r.Context(), src); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, toSourceDTO(src))
}

// handleSourceDelete removes a source (204).
func (s *Server) handleSourceDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteSource(r.Context(), id); err != nil {
		writeError(w, statusForSourceErr(err), err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSourceRefresh triggers an async refresh of one source.
func (s *Server) handleSourceRefresh(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	jobID, err := s.sched.RefreshSource(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job_id": jobID})
}

// handleSourceRefreshAll triggers an async refresh of all sources.
func (s *Server) handleSourceRefreshAll(w http.ResponseWriter, r *http.Request) {
	jobID, err := s.sched.RefreshAll(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job_id": jobID})
}

// statusForSourceErr maps a store source error to an HTTP status.
func statusForSourceErr(err error) int {
	if errors.Is(err, store.ErrSourceNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}
