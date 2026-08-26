package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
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
// them live where possible. requiresReload signals listener/port/mode changes
// that cannot be hot-swapped.
func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	settings, err := config.ParseSettingsJSON(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.cfgMu.Lock()
	// Snapshot the prior Config (by value) so requiresReload can be computed
	// as a real diff against the old listener-level fields, rather than the
	// "field is non-zero" heuristic ApplySettings returns (which is true on
	// every save because the UI always sends Mode + non-zero ports). Only a
	// genuine change to mode/ports forces a reload prompt; everything else is
	// hot-swapped by the save hook.
	prior := *s.cfg
	cfg := *s.cfg
	_ = config.ApplySettings(&cfg, settings) // bool discarded; diff computed below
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
	// requiresReload: only when the listener-level fields the save hook cannot
	// hot-swap (mode, entry ports) actually changed relative to the prior
	// config. BindAddress/AllowLan/EnableMultiPort/PortRange also bind the
	// listener, so a change there forces a reload too.
	requiresReload := cfg.Mode != prior.Mode ||
		cfg.Entry.HTTPPort != prior.Entry.HTTPPort ||
		cfg.Entry.SOCKSPort != prior.Entry.SOCKSPort ||
		cfg.Entry.BindAddress != prior.Entry.BindAddress ||
		cfg.Entry.AllowLan != prior.Entry.AllowLan ||
		cfg.Entry.EnableMultiPort != prior.Entry.EnableMultiPort ||
		cfg.Entry.PortRangeStart != prior.Entry.PortRangeStart ||
		cfg.Entry.PortRangeEnd != prior.Entry.PortRangeEnd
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

// handleConfigExport streams the live configuration as a YAML download. By
// default it redacts secret fields (auth.password, auth.sub_token,
// entry.auth_token, every entry.api_keys[].key, and store.dsn for the
// mysql/postgres drivers) to "<redacted>" so a downloaded file is safe to share
// or stash in version control without leaking credentials. Passing
// ?include_secrets=true returns the full secrets verbatim.
//
// The entire GET /api/config/export path is admin-only: rbacAllowed gates it
// to admin in the GET branch (alongside /api/users and /api/entry/keys) — a
// viewer/operator cannot pull even the redacted export, since it is still a
// full runtime config snapshot (listener ports, bind addresses, source URLs,
// routing rules). The include_secrets=true branch is re-checked here against
// roleFromContext as defense-in-depth, so the secret-bearing path can never
// be served unless the caller is truly an admin, even if a future routing or
// middleware change let a lesser role reach this handler. GET /api/config/export
// is audited via sensitiveReadPrefixes regardless of include_secrets.
//
// The exported YAML is the full runtime config exactly as persisted, so it
// round-trips through POST /api/config/import.
func (s *Server) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	includeSecrets := r.URL.Query().Get("include_secrets") == "true"

	// Defense-in-depth: rbacAllowed already gates GET /api/config/export to
	// admin, so a non-admin would be 403'd in the middleware before reaching
	// here. Re-check the role on the secret-bearing branch anyway so the
	// include_secrets=true path is never served unless the caller is truly an
	// admin, even if a future routing/middleware change let a lesser role
	// through to this handler.
	if includeSecrets && roleFromContext(r.Context()) != store.RoleAdmin {
		writeError(w, http.StatusForbidden, errors.New("exporting with secrets requires admin role"))
		return
	}

	s.cfgMu.RLock()
	cfg := *s.cfg
	s.cfgMu.RUnlock()

	if !includeSecrets {
		redactConfigSecrets(&cfg)
	}

	data, err := yamlMarshal(&cfg)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="config.yaml"`)
	_, _ = w.Write(data)
}

// handleConfigImport replaces the live configuration from an uploaded YAML
// body. It mirrors handlePutConfig's validate→persist→save-hook flow but
// takes a whole Config instead of a Settings patch, so it is the natural
// inverse of handleConfigExport. Only admin may call it (rbacAllowed gates
// /api/config/import), and import is always a mutating audit record.
//
// Import is treated as always reload-required: an imported file may change
// mode/ports/bind addresses that the save hook cannot hot-swap, and we cannot
// cheaply diff an arbitrary imported struct against the prior config, so we
// return reload_required=true and let the operator decide whether to restart.
func (s *Server) handleConfigImport(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var imported config.Config
	if err := yaml.Unmarshal(body, &imported); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid config YAML: %w", err))
		return
	}
	// ApplyDefaults fills anything the file omitted (user_agent, intervals,
	// store path, api addr) so a partial export still imports cleanly.
	imported.ApplyDefaults()
	if err := imported.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Reject imports whose secret fields are the literal "<redacted>"
	// placeholder used by handleConfigExport. A round-trip (export without
	// include_secrets, then import) would otherwise persist "<redacted>" as
	// the real password/sub_token/auth_token/api_key, silently breaking
	// auth. Operators who import a redacted file must re-fill the secrets
	// first. We check Auth.Password, Auth.SubToken, Entry.AuthToken, and
	// each Entry.APIKeys[].Key.
	const placeholder = "<redacted>"
	var redacted []string
	if imported.Auth.Password == placeholder {
		redacted = append(redacted, "auth.password")
	}
	if imported.Auth.SubToken == placeholder {
		redacted = append(redacted, "auth.sub_token")
	}
	if imported.Entry.AuthToken == placeholder {
		redacted = append(redacted, "entry.auth_token")
	}
	for i := range imported.Entry.APIKeys {
		if imported.Entry.APIKeys[i].Key == placeholder {
			redacted = append(redacted, fmt.Sprintf("entry.api_keys[%d].key", i))
		}
	}
	// store.dsn: reject the exact placeholder AND any value derived from it
	// (prefix match). A normalization pass used to append query params to a
	// mysql DSN before this check ran, turning "<redacted>" into
	// "<redacted>?parseTime=true" which slipped past plain equality; the
	// prefix check closes that whole class of bypass.
	if (imported.Store.Driver == "mysql" || imported.Store.Driver == "postgres") &&
		(imported.Store.DSN == placeholder || strings.HasPrefix(imported.Store.DSN, placeholder)) {
		redacted = append(redacted, "store.dsn")
	}
	if len(redacted) > 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("import refused: secret fields are the export placeholder %q: %s", placeholder, strings.Join(redacted, ", ")))
		return
	}

	s.cfgMu.Lock()
	cfg := imported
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reloadRequired": true})
}

// redactConfigSecrets overwrites the credential-bearing fields of c with the
// "<redacted>" placeholder. It mutates the copy the caller already took under
// the read lock, never the live config. A re-import of a redacted file would
// leave "<redacted>" in those slots, which Validate tolerates (they are just
// strings); operators who import a redacted file back must re-fill the secrets.
// store.dsn is also redacted for the mysql/postgres drivers (it embeds the DB
// password); the sqlite DSN is a file path without credentials and is left
// intact.
func redactConfigSecrets(c *config.Config) {
	const placeholder = "<redacted>"
	if c.Auth.Password != "" {
		c.Auth.Password = placeholder
	}
	if c.Auth.SubToken != "" {
		c.Auth.SubToken = placeholder
	}
	if c.Entry.AuthToken != "" {
		c.Entry.AuthToken = placeholder
	}
	for i := range c.Entry.APIKeys {
		if c.Entry.APIKeys[i].Key != "" {
			c.Entry.APIKeys[i].Key = placeholder
		}
	}
	// store.dsn carries the DB password for the mysql/postgres backends
	// (e.g. "user:pass@tcp(...)" or "postgres://user:pass@..."). Redact it for
	// those drivers so a shared export does not leak the DB password. The
	// sqlite DSN is a file path without credentials and is left intact.
	if (c.Store.Driver == "mysql" || c.Store.Driver == "postgres") && c.Store.DSN != "" {
		c.Store.DSN = placeholder
	}
}

// readBody drains r.Body and returns its bytes, capped at maxRequestBody
// (1 MiB) to prevent memory-exhaustion attacks. An oversized body now returns
// an error instead of being silently truncated; callers should map the error
// to 400.
func readBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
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
		// Oversized body: reject rather than silently truncate. The
		// LimitReader stopped reading past maxRequestBody+1, so this is at
		// most maxRequestBody+1 bytes — well over the cap.
		return nil, fmt.Errorf("request body exceeds %d bytes", maxRequestBody)
	}
	return buf, nil
}
