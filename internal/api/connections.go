package api

import (
	"context"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/go-chi/chi/v5"
	"net/http"
	"time"
)

type liveEntry interface {
	Connections(string) []entry.ConnectionInfo
	CloseConnection(string) bool
}

func (s *Server) handleRouteDryRun(w http.ResponseWriter, r *http.Request) {
	var body entry.DryRunInput
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, 400, err)
		return
	}
	service, ok := s.entry.(interface {
		DryRun(context.Context, entry.DryRunInput) (entry.DryRunResult, error)
	})
	if !ok {
		writeError(w, 503, errors.New("entry service is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result, err := service.DryRun(ctx, body)
	if err != nil {
		writeError(w, 400, err)
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) handleConnections(w http.ResponseWriter, r *http.Request) {
	live, ok := s.entry.(liveEntry)
	if !ok {
		writeJSON(w, 200, map[string]any{"items": []entry.ConnectionInfo{}, "total": 0})
		return
	}
	rows := live.Connections(r.URL.Query().Get("search"))
	if roleFromContext(r.Context()) == store.RoleViewer {
		for i := range rows {
			rows[i].ClientID = ""
			rows[i].ClientName = ""
			rows[i].Peer = ""
		}
	}
	page, size := parsePage(r.URL.Query().Get("page"), r.URL.Query().Get("size"))
	start := len(rows)
	if page-1 <= len(rows)/size {
		start = min((page-1)*size, len(rows))
	}
	end := min(start+size, len(rows))
	writeJSON(w, 200, map[string]any{"items": rows[start:end], "total": len(rows)})
}
func (s *Server) handleConnectionClose(w http.ResponseWriter, r *http.Request) {
	if live, ok := s.entry.(liveEntry); ok {
		live.CloseConnection(chi.URLParam(r, "id"))
	}
	w.WriteHeader(204)
}
func (s *Server) handleConnectionsClose(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, 400, err)
		return
	}
	if len(body.IDs) > 500 {
		writeError(w, 400, errors.New("at most 500 connection IDs"))
		return
	}
	closed := 0
	if live, ok := s.entry.(liveEntry); ok {
		seen := map[string]bool{}
		for _, id := range body.IDs {
			if !seen[id] && live.CloseConnection(id) {
				closed++
			}
			seen[id] = true
		}
	}
	writeJSON(w, 200, map[string]int{"closed": closed})
}
