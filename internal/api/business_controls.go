package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"github.com/go-chi/chi/v5"
)

type businessEntry interface {
	ClientPermission(string, string, string) bool
	ClientIdentity(string, string) (string, string, bool)
	ClientAccount(string, string) (string, bool)
	Feedback(string, string, entry.FeedbackInput) error
	Receipts(string, string) []entry.FeedbackReceipt
	Sessions(string, string) []entry.SessionInfo
	RotateSession(context.Context, string, string, string, entry.RotateSessionInput) (entry.SessionInfo, error)
}

func businessKeyPath(method, path string) bool {
	if method == http.MethodGet {
		return path == "/api/sessions" || path == "/api/client/receipts"
	}
	if method != http.MethodPost {
		return false
	}
	if path == "/api/feedback" {
		return true
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/"), "/")
	return len(parts) == 3 && parts[0] == "sessions" && parts[1] != "" && parts[2] == "rotate"
}

func (s *Server) businessClient(w http.ResponseWriter, r *http.Request) (businessEntry, string, string, bool) {
	service, ok := s.entry.(businessEntry)
	if !ok {
		writeError(w, 503, errors.New("entry service is unavailable"))
		return nil, "", "", false
	}
	profile := r.URL.Query().Get("profile")
	if key := r.Header.Get("X-API-Key"); key != "" {
		id, account, valid := service.ClientIdentity(key, profile)
		operation := "sessions"
		if strings.Contains(r.URL.Path, "feedback") || strings.Contains(r.URL.Path, "receipts") {
			operation = "feedback"
		}
		if valid && !service.ClientPermission(key, profile, operation) {
			writeError(w, 403, errors.New("client operation is not permitted"))
			return nil, "", "", false
		}
		if !valid {
			writeError(w, 401, errors.New("invalid client key for this listener"))
			return nil, "", "", false
		}
		return service, id, account, true
	}
	id := r.URL.Query().Get("clientId")
	account, valid := service.ClientAccount(id, profile)
	if !valid {
		writeError(w, 400, errors.New("select a client authorized for this listener"))
		return nil, "", "", false
	}
	return service, id, account, true
}

func (s *Server) handleClientReceipts(w http.ResponseWriter, r *http.Request) {
	service, id, _, ok := s.businessClient(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"items": service.Receipts(id, r.URL.Query().Get("profile"))})
}
func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request) {
	service, id, _, ok := s.businessClient(w, r)
	if !ok {
		return
	}
	var input entry.FeedbackInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	if err := service.Feedback(id, r.URL.Query().Get("profile"), input); err != nil {
		status := 400
		if errors.Is(err, entry.ErrFeedback) {
			status = 403
		}
		if errors.Is(err, entry.ErrFeedbackLimit) {
			status = 429
		}
		writeError(w, status, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	service, _, account, ok := s.businessClient(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"items": service.Sessions(account, r.URL.Query().Get("profile"))})
}
func (s *Server) handleSessionRotate(w http.ResponseWriter, r *http.Request) {
	service, _, account, ok := s.businessClient(w, r)
	if !ok {
		return
	}
	var input entry.RotateSessionInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	result, err := service.RotateSession(r.Context(), account, r.URL.Query().Get("profile"), chi.URLParam(r, "id"), input)
	if err != nil {
		status := 400
		if errors.Is(err, sticky.ErrRotateConflict) || errors.Is(err, entry.ErrNoHealthy) {
			status = 409
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, 200, result)
}
