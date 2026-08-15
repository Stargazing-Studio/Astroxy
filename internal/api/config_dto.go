package api

import (
	"io"
	"net/http"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
)

// defaultWriteFile writes data to path, creating parent dirs.
func defaultWriteFile(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

// yamlMarshal is a small indirection over yaml.Marshal so config handlers keep
// their dependency surface minimal and tests can stub it.
var yamlMarshal = func(c *config.Config) ([]byte, error) {
	return yaml.Marshal(c)
}

// handleGetConfig returns the wire Settings (with hasPassword, never the
// password itself).
func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	cfg := *s.cfg
	s.cfgMu.RUnlock()
	writeJSON(w, http.StatusOK, config.ToSettings(&cfg))
}

// handlePutConfig persists the wire Settings to the config file and applies
// them live where possible. requiresReload signals listener/port changes.
func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	settings, err := config.ParseSettingsJSON(readBody(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.cfgMu.Lock()
	cfg := *s.cfg
	requiresReload := config.ApplySettings(&cfg, settings)
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		s.cfgMu.Unlock()
		writeError(w, http.StatusBadRequest, err)
		return
	}
	data, err := yamlMarshal(&cfg)
	if err != nil {
		s.cfgMu.Unlock()
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := writeFile(s.cfgPath, data); err != nil {
		s.cfgMu.Unlock()
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	*s.cfg = cfg
	onSave := s.onSave
	s.cfgMu.Unlock()

	if onSave != nil {
		if err := onSave(&cfg); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requiresReload": requiresReload})
}

// handleConfigReload re-applies the config (restarts listeners/scheduler).
func (s *Server) handleConfigReload(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	cfg := *s.cfg
	onSave := s.onSave
	s.cfgMu.RUnlock()
	if onSave != nil {
		if err := onSave(&cfg); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// readBody drains r.Body and returns its bytes, capped at maxRequestBody
// (1 MiB) to prevent memory-exhaustion attacks.
func readBody(r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, maxRequestBody+1)
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for {
		n, err := limited.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			break
		}
	}
	if len(buf) > maxRequestBody {
		// Truncate to the limit; callers that need strict enforcement should
		// check the returned length. The LimitReader already stopped reading
		// past maxRequestBody+1, so this is at most maxRequestBody+1 bytes.
		buf = buf[:maxRequestBody]
	}
	return buf
}
