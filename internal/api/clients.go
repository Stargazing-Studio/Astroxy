package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func clientKeys(cfg *config.Config, profile string) (*[]config.APIKeyConfig, string, error) {
	if profile == "" {
		return &cfg.Entry.APIKeys, "default", nil
	}
	for i := range cfg.Entry.Profiles {
		p := &cfg.Entry.Profiles[i]
		if p.Name == profile || p.ProfileID() == profile {
			return &p.APIKeys, p.Name, nil
		}
	}
	return nil, "", errors.New("listener profile no longer exists")
}

type clientDTO struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Fingerprint string               `json:"fingerprint"`
	Legacy      bool                 `json:"legacy"`
	Policy      *config.ClientPolicy `json:"policy"`
}

func (s *Server) handleClientUsage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	s.cfgMu.RLock()
	var found *config.APIKeyConfig
	keys, scope, err := clientKeys(s.cfg, r.URL.Query().Get("profile"))
	if err != nil {
		s.cfgMu.RUnlock()
		writeError(w, 404, err)
		return
	}
	for _, k := range *keys {
		if k.ClientID(scope) == id {
			copy := k
			found = &copy
			break
		}
	}
	s.cfgMu.RUnlock()
	if found == nil {
		writeError(w, 404, errors.New("client no longer exists"))
		return
	}
	account, err := (&usage.Ledger{Store: s.store}).Read(r.Context(), id, found.Policy)
	if err != nil {
		writeError(w, 503, errors.New("usage ledger is unavailable"))
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, account)
}

type clientInput struct {
	Name   string               `json:"name"`
	Policy *config.ClientPolicy `json:"policy"`
}

func publicClient(k config.APIKeyConfig, scope string) clientDTO {
	hash := k.KeyHash
	if hash == "" {
		sum := sha256.Sum256([]byte(k.Key))
		hash = hex.EncodeToString(sum[:])
	}
	return clientDTO{k.ClientID(scope), k.Name, hash[:min(12, len(hash))], k.KeyHash == "", k.Policy}
}
func (s *Server) handleClients(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	keys, scope, err := clientKeys(s.cfg, r.URL.Query().Get("profile"))
	if err != nil {
		s.cfgMu.RUnlock()
		writeError(w, 404, err)
		return
	}
	out := make([]clientDTO, 0, len(*keys))
	for _, k := range *keys {
		out = append(out, publicClient(k, scope))
	}
	s.cfgMu.RUnlock()
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"items": out})
}
func (s *Server) handleClientCreate(w http.ResponseWriter, r *http.Request) {
	s.changeClient(w, r, true, false)
}
func (s *Server) handleClientUpdate(w http.ResponseWriter, r *http.Request) {
	s.changeClient(w, r, false, false)
}
func (s *Server) handleClientKeyRotate(w http.ResponseWriter, r *http.Request) {
	s.changeClient(w, r, false, true)
}

func (s *Server) changeClient(w http.ResponseWriter, r *http.Request, create, rotate bool) {
	var input clientInput
	if !rotate {
		if err := decodeJSON(r, &input); err != nil {
			writeError(w, 400, err)
			return
		}
		input.Name = strings.TrimSpace(input.Name)
		if input.Name == "" || len(input.Name) > 128 || strings.ContainsAny(input.Name, "\r\n\x00") {
			writeError(w, 400, errors.New("client name must be 1-128 bytes"))
			return
		}
		if input.Policy != nil && input.Policy.Selection.Version == 0 {
			input.Policy.Selection.Version = 1
		}
		if err := input.Policy.Validate(); err != nil {
			writeError(w, 400, err)
			return
		}
	}
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.cfgMu.RLock()
	cfg := *s.cfg
	cfg.Entry.APIKeys = append([]config.APIKeyConfig(nil), cfg.Entry.APIKeys...)
	cfg.Entry.Profiles = config.CloneListenerProfiles(cfg.Entry.Profiles)
	s.cfgMu.RUnlock()
	cfg.EnsureClientIDs()
	keys, scope, err := clientKeys(&cfg, r.URL.Query().Get("profile"))
	if err != nil {
		writeError(w, 404, err)
		return
	}
	index := -1
	for i, k := range *keys {
		if k.ClientID(scope) == chi.URLParam(r, "id") {
			index = i
			break
		}
	}
	if !create && index < 0 {
		writeError(w, 404, errors.New("client no longer exists"))
		return
	}
	if create {
		*keys = append(*keys, config.APIKeyConfig{ID: uuid.NewString()})
		index = len(*keys) - 1
	}
	k := &(*keys)[index]
	if !rotate {
		k.Name = input.Name
		k.Policy = input.Policy
	}
	if k.Policy != nil && k.Policy.GroupID != "" {
		group, err := s.selections().Get(r.Context(), k.Policy.GroupID)
		if err != nil || group.Kind != "group" {
			writeError(w, 400, errors.New("client requires an existing business group"))
			return
		}
	}
	secret := ""
	if create || rotate {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			writeError(w, 500, err)
			return
		}
		secret = base64.RawURLEncoding.EncodeToString(buf)
		sum := sha256.Sum256([]byte(secret))
		k.Key = ""
		k.KeyHash = hex.EncodeToString(sum[:])
	}
	if err := cfg.Validate(); err != nil {
		writeError(w, 400, err)
		return
	}
	data, err := yamlMarshal(&cfg)
	if err != nil {
		writeError(w, 500, err)
		return
	}
	if err = writeFile(s.cfgPath, data); err != nil {
		writeError(w, 500, err)
		return
	}
	s.cfgMu.Lock()
	s.cfg.Entry.APIKeys = cfg.Entry.APIKeys
	s.cfg.Entry.Profiles = cfg.Entry.Profiles
	hook := s.onSave
	s.cfgMu.Unlock()
	if r.URL.Query().Get("profile") == "" && s.keyManager != nil {
		s.keyManager.UpdateAPIKeys(toEntryAPIKeysProxy(cfg.Entry.APIKeys))
	}
	if runtime, ok := s.entry.(interface {
		UpdateProfileClients(string, []config.APIKeyConfig) bool
	}); ok && r.URL.Query().Get("profile") != "" {
		runtime.UpdateProfileClients(r.URL.Query().Get("profile"), *keys)
	}
	if hook != nil {
		if err = hook(&cfg); err != nil {
			writeError(w, 503, errors.New("client saved, but runtime reload failed; reload configuration"))
			return
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	status := 200
	if create {
		status = 201
	}
	writeJSON(w, status, map[string]any{"client": publicClient(*k, scope), "key": secret})
}
