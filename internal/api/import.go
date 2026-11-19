package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/importer"
)

// importBody is the POST /api/import[/parse] body.
type importBody struct {
	Content string `json:"content"`
	Format  string `json:"format"`
}

// handleImportParse is the dry-run parse: classify content without saving.
func (s *Server) handleImportParse(w http.ResponseWriter, r *http.Request) {
	var body importBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	res := importer.Parse(body.Content, body.Format)
	writeJSON(w, http.StatusOK, map[string]any{
		"detectedFormat": res.DetectedFormat,
		"valid":          len(res.Valid),
		"invalid":        res.Invalid,
		"duplicate":      res.Duplicate,
		"errors":         res.Errors,
	})
}

// handleImport parses and saves the nodes as a manual source.
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	var body importBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	name := r.URL.Query().Get("source")
	if strings.TrimSpace(name) == "" {
		name = "manual"
	}
	if s.store == nil {
		writeError(w, http.StatusInternalServerError, errors.New("no store"))
		return
	}
	s.nodeWriteGuard.Lock()
	res, err := importer.Import(r.Context(), s.store, body.Content, body.Format, name)
	s.nodeWriteGuard.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodeIDs":   res.NodeIDs,
		"batchID":   s.importBatches.add(res.NodeIDs, s.nowT()),
		"imported":  res.Imported,
		"valid":     res.Valid,
		"invalid":   res.Invalid,
		"duplicate": res.Duplicate,
	})
}
