package api

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/importer"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// importBody is the POST /api/import[/parse] body.
type importBody struct {
	Content    string `json:"content"`
	Format     string `json:"format"`
	BareScheme string `json:"bareScheme"`
}

func decodeImportBody(w http.ResponseWriter, r *http.Request, body *importBody) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 6*importer.MaxTextBytes+1024)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, errors.New("expected one JSON object"))
		return false
	}
	if len(body.Content) > importer.MaxTextBytes {
		writeError(w, http.StatusRequestEntityTooLarge, errors.New("import text exceeds 2 MiB"))
		return false
	}
	if body.BareScheme != "" && body.BareScheme != "http" && body.BareScheme != "socks5" {
		writeError(w, http.StatusBadRequest, errors.New("bareScheme must be http or socks5"))
		return false
	}
	return true
}

// handleImportParse is the dry-run parse: classify content without saving.
func (s *Server) handleImportParse(w http.ResponseWriter, r *http.Request) {
	var body importBody
	if !decodeImportBody(w, r, &body) {
		return
	}
	res := importer.Parse(body.Content, body.Format, importer.Options{BareScheme: body.BareScheme})
	type previewNode struct {
		ID       string `json:"id"`
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Scheme   string `json:"scheme"`
		Name     string `json:"name"`
		Existing bool   `json:"existing"`
	}
	preview := make([]previewNode, 0, min(100, len(res.Valid)))
	existingCount := 0
	if body.Format == importer.FormatFreeText && s.store != nil {
		ids := make([]string, 0, 2*len(res.Valid))
		for _, p := range res.Valid {
			ids = append(ids, p.ID, model.LegacyProxyID(p))
		}
		existing, err := store.GetMany(r.Context(), s.store, ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, p := range res.Valid {
			_, known := existing[p.ID]
			if legacy, ok := existing[model.LegacyProxyID(p)]; ok && model.ConfigHashOf(legacy) == model.ConfigHashOf(p) {
				known = true
			}
			if known {
				existingCount++
			}
			if len(preview) < 100 {
				name := p.Name
				if strings.Contains(name, "://") {
					name = net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
				}
				preview = append(preview, previewNode{ID: p.ID, Host: p.Host, Port: p.Port, Scheme: p.Scheme, Name: name, Existing: known})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"detectedFormat": res.DetectedFormat,
		"valid":          len(res.Valid),
		"invalid":        res.Invalid,
		"duplicate":      res.Duplicate,
		"errors":         res.Errors,
		"existing":       existingCount,
		"preview":        preview,
	})
}

// handleImport parses and saves the nodes as a manual source.
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	var body importBody
	if !decodeImportBody(w, r, &body) {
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
	res, err := importer.Import(r.Context(), s.store, body.Content, body.Format, name, importer.Options{BareScheme: body.BareScheme})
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
		"existing":  res.Existing,
	})
}
