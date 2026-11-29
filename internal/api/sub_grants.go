package api

import (
	"context"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/subgrant"
	"github.com/go-chi/chi/v5"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type grantContextKey struct{}

func (s *Server) grants() subgrant.Service { return subgrant.Service{Store: s.store, Now: s.nowT} }
func grantError(w http.ResponseWriter, err error) {
	code := 400
	switch {
	case errors.Is(err, subgrant.ErrUnauthorized):
		code = 401
	case errors.Is(err, subgrant.ErrConflict):
		code = 409
	case errors.Is(err, store.ErrNotFound):
		code = 404
	}
	writeError(w, code, err)
}

func (s *Server) handleGrants(w http.ResponseWriter, r *http.Request) {
	rows, err := s.grants().List(r.Context())
	if err != nil {
		writeError(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": rows})
}
func (s *Server) handleGrantCreate(w http.ResponseWriter, r *http.Request) {
	var g subgrant.Grant
	if err := decodeJSON(r, &g); err != nil {
		writeError(w, 400, err)
		return
	}
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	if g.ClientID != "" {
		s.cfgMu.RLock()
		found := false
		for _, k := range s.cfg.Entry.APIKeys {
			found = found || k.ClientID("default") == g.ClientID
		}
		for _, p := range s.cfg.Entry.Profiles {
			for _, k := range p.APIKeys {
				found = found || k.ClientID(p.Name) == g.ClientID
			}
		}
		s.cfgMu.RUnlock()
		if !found {
			writeError(w, 400, errors.New("clientId does not exist"))
			return
		}
	}
	g, token, err := s.grants().Create(r.Context(), g)
	if err != nil {
		grantError(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"grant": g, "token": token, "path": "/api/sub/g/" + g.ID + "?token=" + url.QueryEscape(token)})
}
func (s *Server) handleGrantRotate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version      uint64 `json:"version"`
		GraceSeconds int    `json:"graceSeconds"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, 400, err)
		return
	}
	g, token, err := s.grants().Rotate(r.Context(), chi.URLParam(r, "id"), body.Version, body.GraceSeconds)
	if err != nil {
		grantError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"grant": g, "token": token, "path": "/api/sub/g/" + g.ID + "?token=" + url.QueryEscape(token)})
}
func (s *Server) handleGrantRevoke(w http.ResponseWriter, r *http.Request) {
	version, err := strconv.ParseUint(r.URL.Query().Get("version"), 10, 64)
	if err != nil {
		writeError(w, 400, err)
		return
	}
	if err = s.grants().Revoke(r.Context(), chi.URLParam(r, "id"), version); err != nil {
		grantError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) handleGrantAudit(w http.ResponseWriter, r *http.Request) {
	rows, err := s.grants().Audit(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		grantError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": rows})
}

type subscriptionWriter struct {
	http.ResponseWriter
	status int
	bytes  uint64
	nodes  int
}

func (w *subscriptionWriter) WriteHeader(code int) {
	if w.status != 0 {
		return
	}
	w.status = code
	w.nodes, _ = strconv.Atoi(w.Header().Get("X-Astroxy-Node-Count"))
	w.ResponseWriter.WriteHeader(code)
}
func (w *subscriptionWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += uint64(n)
	return n, err
}

func (s *Server) handleGrantSubscription(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	presented := r.URL.Query().Get("token")
	if presented == "" {
		presented = r.Header.Get("X-Sub-Token")
	}
	g, err := s.grants().Authorize(r.Context(), chi.URLParam(r, "id"), presented)
	if err != nil {
		if errors.Is(err, subgrant.ErrUnauthorized) {
			grantError(w, err)
		} else {
			writeError(w, 503, errors.New("subscription storage unavailable; retry later"))
		}
		return
	}
	if g.ClientID != "" {
		s.cfgMu.RLock()
		found := false
		for _, k := range s.cfg.Entry.APIKeys {
			found = found || k.ClientID("default") == g.ClientID
		}
		s.cfgMu.RUnlock()
		if !found {
			grantError(w, subgrant.ErrUnauthorized)
			return
		}
	}
	request := r.Clone(context.WithValue(r.Context(), grantContextKey{}, g))
	q := url.Values{"format": {g.Format}, "limit": {strconv.Itoa(g.Limit)}, "name_template": {g.NameTemplate}, "selection_id": {g.GroupID}, "probe_view": {g.Spec.ProbeView}}
	request.URL.RawQuery = q.Encode()
	writer := &subscriptionWriter{ResponseWriter: w}
	s.handleSub(writer, request)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	err = s.grants().Record(ctx, g.ID, subgrant.Audit{Bytes: writer.bytes, Format: g.Format, View: g.Spec.ProbeView, IP: auth.ClientIPFromRequest(r), UserAgent: r.UserAgent(), Nodes: writer.nodes, Status: writer.status})
	if err != nil && s.logs != nil {
		s.logs.AppendWith("warn", "subscription audit could not be persisted", g.ID, "", s.nowT())
	}
}

func (s *Server) subscriptionMetadataFor(r *http.Request) config.SubscriptionConfig {
	if grant, ok := r.Context().Value(grantContextKey{}).(subgrant.Grant); ok {
		return config.SubscriptionConfig{Title: grant.Name, UpdateIntervalHours: grant.UpdateHours}
	}
	return s.subscriptionMetadata()
}
