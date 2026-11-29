package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

var errSourceURLNotAbsolute = errors.New("source URL must be an absolute http(s) URL")

// sourceCreateBody is the POST /api/sources body.
type sourceCreateBody struct {
	Asset           model.AssetMetadata `json:"asset"`
	ExtractRegex    string              `json:"extractRegex"`
	Name            string              `json:"name"`
	URL             string              `json:"url"`
	Format          string              `json:"format"`
	Type            string              `json:"type"`
	Scheme          string              `json:"scheme"`
	TimeoutS        int                 `json:"timeout_s"`
	RefreshInterval *string             `json:"refreshInterval"`
	Enabled         *bool               `json:"enabled"`
}

// knownSourceSchemes is the set of proxy schemes an operator may pin as a
// source's default for type-less entries (e.g. a bare host:port list). An empty
// scheme is valid and means "adapter default" (http).
var knownSourceSchemes = map[string]bool{
	model.SchemeHTTP:      true,
	model.SchemeHTTPS:     true,
	model.SchemeSocks5:    true,
	model.SchemeSocks4:    true,
	model.SchemeSS:        true,
	model.SchemeVMess:     true,
	model.SchemeTrojan:    true,
	model.SchemeVLESS:     true,
	model.SchemeTUIC:      true,
	model.SchemeHysteria2: true,
	model.SchemeAnyTLS:    true,
}

// normalizeSourceScheme lower-cases a source scheme and rejects unknown ones.
// Empty is allowed (adapter default); without this a typo like "sock5" would be
// persisted and every type-less node from the source silently mislabeled.
func normalizeSourceScheme(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", nil
	}
	if !knownSourceSchemes[s] {
		return "", fmt.Errorf("unknown scheme %q", raw)
	}
	return s, nil
}

// handleSourcesList returns all sources.
func (s *Server) handleSourcesList(w http.ResponseWriter, r *http.Request) {
	srcs, err := s.store.ListSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]sourceDTO, 0, len(srcs))
	s.cfgMu.RLock()
	interval, autoRefresh := s.cfg.EffectiveRefreshInterval(), s.cfg.AutoRefresh
	s.cfgMu.RUnlock()
	for _, src := range srcs {
		if sched, ok := s.sched.(interface{ NextSourceRefresh(store.Source) time.Time }); ok {
			src.NextRefresh = sched.NextSourceRefresh(src)
		} else if !src.Enabled || !autoRefresh || src.Type == "manual" {
			src.NextRefresh = time.Time{}
		} else if !src.LastRefresh.IsZero() {
			src.NextRefresh = src.LastRefresh.Add(src.EffectiveRefreshInterval(interval))
		}
		out = append(out, toSourceDTO(src))
	}
	writeJSON(w, http.StatusOK, out)
}

// rebuildSources live-reloads the in-memory source set from the store after a
// Sources CRUD operation so the scheduler's next FetchAll and manual
// RefreshSource see the change without a process restart. The store is the
// single source of truth: the manager is rebuilt from the persisted records
// (not from the unchanged cfg.Sources slice, which is only the startup seed), so
// create / disable / delete / url-change all take effect. It is a no-op when no
// source manager / fetcher is wired (tests, or a config-only deployment). A
// Rebuild failure is recorded in the audit log buffer (so it surfaces in
// /api/logs) but does not roll back the already-persisted record — the source is
// stored, the live set simply keeps serving the old set until the operator fixes
// the bad entry and retries (Rebuild itself is atomic: a single bad source
// cannot wipe the currently-serving set).
func (s *Server) rebuildSources(ctx context.Context) {
	defer func() {
		if sched, ok := s.sched.(interface{ NotifySourcesChanged() }); ok {
			sched.NotifySourcesChanged()
		}
	}()
	if s.sourceMgr == nil || s.sourceFetch == nil {
		return
	}
	srcs, err := s.store.ListSources(ctx)
	if err != nil {
		if s.logs != nil {
			s.logs.Append("error", "source rebuild: list sources failed: "+err.Error())
		}
		return
	}
	s.cfgMu.RLock()
	cfg := *s.cfg
	s.cfgMu.RUnlock()
	cfg.Sources = source.ConfigFromStoreSources(srcs)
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
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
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
	scheme, err := normalizeSourceScheme(body.Scheme)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if body.TimeoutS < 0 {
		writeError(w, http.StatusBadRequest, errors.New("timeout_s must be >= 0"))
		return
	}
	src := store.Source{
		Asset:           body.Asset,
		ExtractRegex:    body.ExtractRegex,
		ID:              store.SourceID(body.Name, body.URL),
		Name:            body.Name,
		URL:             body.URL,
		Type:            orDefault(body.Type, "subscription"),
		Format:          orDefault(body.Format, "auto"),
		Scheme:          scheme,
		TimeoutS:        body.TimeoutS,
		Enabled:         true,
		RefreshInterval: "6h",
	}
	if body.RefreshInterval != nil {
		src.RefreshInterval = *body.RefreshInterval
	}
	if body.Enabled != nil {
		src.Enabled = *body.Enabled
	}
	if err := validateSource(src); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if _, err := s.store.GetSource(r.Context(), src.ID); err == nil {
		writeError(w, http.StatusConflict, store.ErrSourceConflict)
		return
	} else if !errors.Is(err, store.ErrSourceNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.SaveSource(r.Context(), src); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Sync the in-memory source set so the next FetchAll and manual refresh pick
	// up the new source without a restart. The store is the source of truth, so
	// rebuildSources re-reads it and hot-swaps the manager's source set.
	s.rebuildSources(r.Context())
	writeJSON(w, http.StatusCreated, toSourceDTO(src))
}

// handleSourceUpdate updates a source (partial).
func (s *Server) handleSourceUpdate(w http.ResponseWriter, r *http.Request) {
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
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
	for _, key := range []string{"name", "url", "format", "scheme", "refreshInterval", "extractRegex"} {
		if value, present := body[key]; present {
			if _, ok := value.(string); !ok {
				writeError(w, http.StatusBadRequest, fmt.Errorf("%s must be a string", key))
				return
			}
		}
	}
	if value, ok := body["asset"]; ok {
		asset, err := patchAsset(value)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		src.Asset = asset
	}
	if value, present := body["enabled"]; present {
		if _, ok := value.(bool); !ok {
			writeError(w, http.StatusBadRequest, errors.New("enabled must be a boolean"))
			return
		}
	}
	if value, present := body["timeout_s"]; present {
		n, ok := value.(float64)
		if !ok || n < 0 || n != math.Trunc(n) || n > float64(math.MaxInt64/int64(time.Second)) {
			writeError(w, http.StatusBadRequest, errors.New("timeout_s must be a non-negative integer number of seconds within the duration range"))
			return
		}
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
	if v, ok := body["extractRegex"].(string); ok {
		src.ExtractRegex = v
	}
	if v, ok := body["scheme"].(string); ok {
		scheme, err := normalizeSourceScheme(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		src.Scheme = scheme
	}
	if v, ok := body["timeout_s"].(float64); ok {
		if v < 0 {
			writeError(w, http.StatusBadRequest, errors.New("timeout_s must be >= 0"))
			return
		}
		src.TimeoutS = int(v)
	}
	if v, ok := body["refreshInterval"].(string); ok {
		src.RefreshInterval = v
	}
	if v, ok := body["enabled"].(bool); ok {
		src.Enabled = v
	}
	if err := validateSource(src); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	src.ID = store.SourceID(src.Name, src.URL)
	s.cfgMu.RLock()
	fallback := s.cfg.EffectiveRefreshInterval()
	s.cfgMu.RUnlock()
	if err := s.store.UpdateSource(r.Context(), id, func(current *store.Source) error {
		if current.RefreshInterval != src.RefreshInterval && !current.LastRefresh.IsZero() {
			current.NextRefresh = current.LastRefresh.Add(src.EffectiveRefreshInterval(fallback))
		}
		current.ID, current.Name, current.URL = src.ID, src.Name, src.URL
		current.Format, current.Scheme, current.TimeoutS = src.Format, src.Scheme, src.TimeoutS
		current.ExtractRegex = src.ExtractRegex
		current.Asset = src.Asset
		current.Enabled, current.RefreshInterval = src.Enabled, src.RefreshInterval
		src = *current
		return nil
	}); err != nil {
		writeError(w, statusForSourceErr(err), err)
		return
	}
	// The store is the source of truth for the live set: rebuild the manager
	// from it so the edit (enable/disable/url-change/delete) takes effect on the
	// next periodic fetch and on manual refresh.
	s.rebuildSources(r.Context())
	writeJSON(w, http.StatusOK, toSourceDTO(src))
}

// handleSourceDelete removes a source (204).
func (s *Server) handleSourceDelete(w http.ResponseWriter, r *http.Request) {
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteSource(r.Context(), id); err != nil {
		writeError(w, statusForSourceErr(err), err)
		return
	}
	// The store is the source of truth: the rebuild drops the deleted source
	// from the live set so it is no longer fetched.
	s.rebuildSources(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

// handleSourceRefresh waits for the shared source job to finish.
func (s *Server) handleSourceRefresh(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	jobID, err := s.sched.RefreshSource(r.Context(), id)
	if err != nil {
		writeError(w, statusForSourceErr(err), err)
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
	if errors.Is(err, store.ErrSourceConflict) || errors.Is(err, scheduler.ErrSourceDisabled) {
		return http.StatusConflict
	}
	if errors.Is(err, store.ErrSourceNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func validateSource(src store.Source) error {
	if err := src.Asset.Validate(); err != nil {
		return err
	}
	if err := model.ValidateExtraction(src.ExtractRegex); err != nil {
		return err
	}
	if src.ExtractRegex != "" && src.Format != "" && src.Format != "auto" && src.Format != "raw" {
		return errors.New("custom extraction requires auto or raw format")
	}
	switch src.Format {
	case "", "auto", "raw", "base64", "clash", "json":
	default:
		return errors.New("format must be auto, raw, base64, clash or json")
	}
	switch src.Type {
	case "", "subscription", "manual", "list", "geonode", "clash", "base64", "listparser", "clashyaml", "v2base64":
	default:
		return errors.New("unknown source type")
	}
	if src.TimeoutS < 0 || int64(src.TimeoutS) > math.MaxInt64/int64(time.Second) {
		return errors.New("timeout_s is outside the duration range")
	}
	if strings.TrimSpace(src.Name) == "" {
		return errors.New("name required")
	}
	if src.Type != "manual" {
		u, err := url.Parse(src.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return errSourceURLNotAbsolute
		}
	}
	if src.RefreshInterval != "" {
		d, err := time.ParseDuration(src.RefreshInterval)
		if err != nil || d <= 0 {
			return errors.New("refreshInterval must be a positive duration, such as 1h")
		}
	}
	return nil
}
