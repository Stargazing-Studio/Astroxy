package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
)

var errEntryKeysNotConfigured = errors.New("entry key manager not configured")
var errEntryKeyNameRequired = errors.New("name is required")

type entryKeyDTO struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

type entryKeyInput struct {
	entryKeyDTO
	Replace *bool `json:"replace,omitempty"`
}

type entryKeysResponse struct {
	Keys []entryKeyDTO `json:"keys"`
}

// Admin-only: the response contains the complete keys.
func (s *Server) handleEntryKeysList(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	keys := append([]config.APIKeyConfig(nil), s.cfg.Entry.APIKeys...)
	s.cfgMu.RUnlock()
	out := make([]entryKeyDTO, 0, len(keys))
	for _, k := range keys {
		out = append(out, entryKeyDTO{Name: k.Name, Key: k.Key})
	}
	writeJSON(w, http.StatusOK, entryKeysResponse{Keys: out})
}

// Omitted replace preserves legacy upsert behavior.
func (s *Server) handleEntryKeyCreate(w http.ResponseWriter, r *http.Request) {
	if s.keyManager == nil {
		writeError(w, http.StatusServiceUnavailable, errEntryKeysNotConfigured)
		return
	}
	var dto entryKeyInput
	if err := decodeJSON(r, &dto); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	dto.Name = strings.TrimSpace(dto.Name)
	if dto.Name == "" {
		writeError(w, http.StatusBadRequest, errEntryKeyNameRequired)
		return
	}
	if dto.Key == "" {
		writeError(w, http.StatusBadRequest, errors.New("key is required"))
		return
	}
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.cfgMu.Lock()
	updated := make([]config.APIKeyConfig, 0, len(s.cfg.Entry.APIKeys)+1)
	replaced := false
	for _, k := range s.cfg.Entry.APIKeys {
		if strings.TrimSpace(k.Name) == dto.Name {
			if dto.Replace != nil && !*dto.Replace {
				s.cfgMu.Unlock()
				writeError(w, http.StatusConflict, errors.New("key name already exists; reload the key list before replacing it"))
				return
			}
			updated = append(updated, config.APIKeyConfig{Name: dto.Name, Key: dto.Key})
			replaced = true
			continue
		}
		updated = append(updated, k)
	}
	if !replaced {
		updated = append(updated, config.APIKeyConfig{Name: dto.Name, Key: dto.Key})
	}
	cfg := *s.cfg
	cfg.Entry.APIKeys = updated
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
	s.cfg.Entry.APIKeys = updated
	onSave := s.onSave
	s.cfgMu.Unlock()

	entryKeys := toEntryAPIKeysProxy(updated)
	s.keyManager.UpdateAPIKeys(entryKeys)
	s.keyManager.UpdateRules(toEntryRulesProxy(cfg.Entry.Rules))

	if onSave != nil {
		_ = onSave(&cfg)
	}
	writeJSON(w, http.StatusCreated, entryKeyDTO{Name: dto.Name, Key: dto.Key})
}

func (s *Server) handleEntryKeyDelete(w http.ResponseWriter, r *http.Request) {
	if s.keyManager == nil {
		writeError(w, http.StatusServiceUnavailable, errEntryKeysNotConfigured)
		return
	}
	name := chi.URLParam(r, "name")
	if r.URL.RawPath != "" {
		decoded, err := url.PathUnescape(name)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		name = decoded
	}
	name = strings.TrimSpace(name)
	if name == "" {
		writeError(w, http.StatusBadRequest, errEntryKeyNameRequired)
		return
	}
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.cfgMu.Lock()
	updated := make([]config.APIKeyConfig, 0, len(s.cfg.Entry.APIKeys))
	found := false
	for _, k := range s.cfg.Entry.APIKeys {
		if strings.TrimSpace(k.Name) == name {
			found = true
			continue
		}
		updated = append(updated, k)
	}
	if !found {
		s.cfgMu.Unlock()
		writeError(w, http.StatusNotFound, errors.New("key not found"))
		return
	}
	cfg := *s.cfg
	cfg.Entry.APIKeys = updated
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
	s.cfg.Entry.APIKeys = updated
	onSave := s.onSave
	s.cfgMu.Unlock()

	s.keyManager.UpdateAPIKeys(toEntryAPIKeysProxy(updated))
	s.keyManager.UpdateRules(toEntryRulesProxy(cfg.Entry.Rules))

	if onSave != nil {
		_ = onSave(&cfg)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": name})
}

func toEntryAPIKeysProxy(ks []config.APIKeyConfig) []entry.APIKey {
	out := make([]entry.APIKey, len(ks))
	for i, k := range ks {
		out[i] = entry.APIKey{Name: k.Name, Key: k.Key}
	}
	return out
}

func toEntryRulesProxy(rs []config.RuleConfig) []entry.RuleConfig {
	return append([]entry.RuleConfig(nil), rs...)
}
