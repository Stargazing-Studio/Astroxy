package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"net/http"
	"sort"
	"time"
)

func (s *Server) handleDueAssets(w http.ResponseWriter, r *http.Request) {
	type assetItem struct {
		Kind  string              `json:"kind"`
		ID    string              `json:"id"`
		Name  string              `json:"name"`
		Asset model.AssetMetadata `json:"asset"`
	}
	items := []assetItem{}
	until := s.nowT().Add(30 * 24 * time.Hour)
	appendAsset := func(kind, id, name string, a model.AssetMetadata) {
		expiry, err := time.Parse(time.RFC3339, a.ExpiresAt)
		if err == nil && !expiry.After(until) {
			items = append(items, assetItem{kind, id, name, a})
		}
	}
	nodes, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	sources, err := s.store.ListSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, p := range nodes {
		appendAsset("node", p.ID, p.DisplayName(), p.Asset)
	}
	for _, src := range sources {
		appendAsset("source", src.ID, src.Name, src.Asset)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, _ := time.Parse(time.RFC3339, items[i].Asset.ExpiresAt)
		b, _ := time.Parse(time.RFC3339, items[j].Asset.ExpiresAt)
		return a.Before(b)
	})
	total := len(items)
	if total > 100 {
		items = items[:100]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}
