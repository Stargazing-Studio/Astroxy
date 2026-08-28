// This file implements the per-client entry API key CRUD endpoints under
// /api/entry/keys (list/create/delete). Keys are persisted to the config file
// and hot-swapped into the live entry service via the KeyManager hook so
// subsequent connections honour them immediately without a restart.
package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
)

var errEntryKeysNotConfigured = errors.New("entry key manager not configured")
var errEntryKeyNameRequired = errors.New("name is required")

// entryKeyDTO is the wire form of a per-client entry API key. It mirrors
// config.APIKeyConfig but keeps a stable JSON shape independent of the config
// layer's tags.
type entryKeyDTO struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// entryKeysResponse is the payload returned by GET /api/entry/keys.
type entryKeysResponse struct {
	Keys []entryKeyDTO `json:"keys"`
}

// handleEntryKeysList returns the current per-client entry API key set. The key
// material IS included — these are operational secrets the operator manages
// (not the admin login password), and the create/delete endpoints need the
// exact same shape to round-trip. The SPA is expected to mask the Key field in
// the UI.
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

// handleEntryKeyCreate adds a new per-client key (or replaces one with the same
// name). The body is {name, key}. On success the new key set is persisted to
// the config file and hot-swapped into the live entry service via the
// KeyManager hook so subsequent connections honour it immediately.
func (s *Server) handleEntryKeyCreate(w http.ResponseWriter, r *http.Request) {
	if s.keyManager == nil {
		writeError(w, http.StatusServiceUnavailable, errEntryKeysNotConfigured)
		return
	}
	var dto entryKeyDTO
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
	// Build the new key list: replace any existing key with the same name, else
	// append. Names are unique (validated by config.Validate) so a POST against
	// an existing name is an upsert rather than a duplicate.
	s.cfgMu.Lock()
	updated := make([]config.APIKeyConfig, 0, len(s.cfg.Entry.APIKeys)+1)
	replaced := false
	for _, k := range s.cfg.Entry.APIKeys {
		if strings.TrimSpace(k.Name) == dto.Name {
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

	// Push the live key set into the entry service. The KeyManager hook
	// (wired by main) forwards this to entry.Service.UpdateAPIKeys, which
	// swaps the in-memory snapshot atomically so in-flight connections keep
	// the old set and the next connection sees the new one.
	entryKeys := toEntryAPIKeysProxy(updated)
	s.keyManager.UpdateAPIKeys(entryKeys)
	// Also push rules so the hook contract stays symmetric (the config save
	// hook in main updates both keys + rules; here we only changed keys, but
	// re-applying the unchanged rules is a no-op).
	s.keyManager.UpdateRules(toEntryRulesProxy(cfg.Entry.Rules))

	if onSave != nil {
		// Run the full save hook so any other subscriber of config changes is
		// notified. A failure here doesn't roll back the file write above, but
		// the next reload will re-read the persisted state.
		_ = onSave(&cfg)
	}
	writeJSON(w, http.StatusCreated, entryKeyDTO{Name: dto.Name, Key: dto.Key})
}

// handleEntryKeyDelete removes the key with the given {name}. 404 when no key
// with that name exists. On success the updated key set is persisted + hot-
// swapped into the live entry service.
func (s *Server) handleEntryKeyDelete(w http.ResponseWriter, r *http.Request) {
	if s.keyManager == nil {
		writeError(w, http.StatusServiceUnavailable, errEntryKeysNotConfigured)
		return
	}
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, errEntryKeyNameRequired)
		return
	}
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

// toEntryAPIKeysProxy converts the config-layer key list to the entry-layer
// type. Kept in the api package (rather than reusing main.go's helper) so the
// api package stays self-contained for tests.
func toEntryAPIKeysProxy(ks []config.APIKeyConfig) []entry.APIKey {
	out := make([]entry.APIKey, len(ks))
	for i, k := range ks {
		out[i] = entry.APIKey{Name: k.Name, Key: k.Key}
	}
	return out
}

// toEntryRulesProxy converts the config-layer rule list to the entry-layer
// type alias.
func toEntryRulesProxy(rs []config.RuleConfig) []entry.RuleConfig {
	return append([]entry.RuleConfig(nil), rs...)
}
