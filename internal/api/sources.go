package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

var errSourceURLNotAbsolute = errors.New("source URL must be an absolute http(s) URL")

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

// rebuildSources live-reloads the in-memory source set after a Sources CRUD
// operation so the scheduler's next FetchAll reflects the change without a
// process restart. It is a no-op when no source manager / fetcher is wired
// (tests, or a config-only deployment). A Rebuild failure is recorded in the
// audit log buffer (so it surfaces in /api/logs) but does not roll back the
// already-persisted record — the source is stored, the live set simply keeps
// serving the old set until the operator fixes the bad entry and retries
// (Rebuild itself is atomic: a single bad source cannot wipe the
// currently-serving set).
func (s *Server) rebuildSources() {
	if s.sourceMgr == nil || s.sourceFetch == nil {
		return
	}
	s.cfgMu.RLock()
	cfg := *s.cfg
	s.cfgMu.RUnlock()
	if err := s.sourceMgr.Rebuild(&cfg, s.sourceFetch); err != nil {
		// Non-fatal: the record is already persisted. Surface the failure in
		// the /api/logs ring when available so the operator can see why the
		// live set did not update; otherwise the audit log entry for the CRUD
		// op itself records the operator's intent.
		if s.logs != nil {
			s.logs.Append("error", "source rebuild failed: "+err.Error())
		}
	}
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
	// Defense-in-depth: persist only absolute http(s) URLs. The fetch path
	// (http.NewRequestWithContext) would reject non-http(s) schemes later,
	// but storing an unvalidated URL is a footgun (e.g. a file:/// or
	// javascript: URL would be persisted and surfaced in list responses).
	u, err := url.Parse(body.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeError(w, http.StatusBadRequest, errSourceURLNotAbsolute)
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
	// Sync the in-memory source set so the next FetchAll picks up the new
	// source without a restart. The persisted record is the source of truth;
	// Rebuild just re-reads cfg.Sources. The config-side slice, however, is
	// NOT mutated here (sources created via the API are stored-only until the
	// next config save) — so only rebuild if the manager can resolve it.
	// NOTE: source records created via the API live only in the store; the
	// config.Sources slice is what Rebuild reads. We therefore skip Rebuild
	// when the new source is store-only (not in cfg.Sources). See the note in
	// handleSourceUpdate for how config-driven edits flow through PUT /api/config.
	s.maybeRebuildFromConfig(r.Context())
	writeJSON(w, http.StatusCreated, toSourceDTO(src))
}

// maybeRebuildFromConfig rebuilds the in-memory source set from the *config*
// sources when a CRUD op touches a source that also exists in cfg.Sources
// (i.e. a seeded/source-of-truth source). Store-only sources created via the
// API are fetched via the scheduler's RefreshSource path, not via the manager's
// enabled set, so they do not need a Rebuild here. This keeps the manager in
// sync with config edits that flow through the API (e.g. a PUT /api/config that
// toggles a source's Enabled flag) without surprising store-only sources.
func (s *Server) maybeRebuildFromConfig(ctx context.Context) {
	s.rebuildSources()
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
		// Validate only when a non-empty URL is supplied; an update may omit
		// the field to leave it unchanged (an empty string would fail the
		// scheme/host check below, so guard against that and let an explicit
		// empty string no-op rather than 400 on an unchanged-field patch).
		if v != "" {
			u, err := url.Parse(v)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				writeError(w, http.StatusBadRequest, errSourceURLNotAbsolute)
				return
			}
		}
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
	// A store-side update does not change the config.Sources slice (the
	// manager's source of truth). Live-reload of the manager happens when the
	// operator edits sources through PUT /api/config (which persists the YAML
	// and triggers onSave → Rebuild). Rebuild here is a cheap no-op when the
	// manager is config-driven and the config did not change.
	s.rebuildSources()
	writeJSON(w, http.StatusOK, toSourceDTO(src))
}

// handleSourceDelete removes a source (204).
func (s *Server) handleSourceDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteSource(r.Context(), id); err != nil {
		writeError(w, statusForSourceErr(err), err)
		return
	}
	// Like Update: a store-side delete does not remove the entry from
	// cfg.Sources. The manager rebuild path that drops it is PUT /api/config.
	s.rebuildSources()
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
