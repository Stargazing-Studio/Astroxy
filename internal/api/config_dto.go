package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
// password itself). The subscription token is a shared credential for the
// public /api/sub feed, so it is echoed only to an admin caller; a
// viewer/operator gets an empty subToken (GET /api/config is readable by every
// authenticated role) and ApplySettings' non-empty guard keeps their later save
// from wiping it.
func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	cfg := *s.cfg
	requiresReload := s.restartRequired(&cfg)
	s.cfgMu.RUnlock()
	out := config.ToSettings(&cfg)
	out.RequiresReload = requiresReload
	if role := roleFromContext(r.Context()); role != "" && role != store.RoleAdmin {
		out.SubToken = ""
		out.SubscriptionTemplates = nil
		out.ListenerProfiles = nil
		out.Alerts = nil
		out.Engine = nil
	}
	writeJSON(w, http.StatusOK, out)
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
	var explicit struct {
		Subscription json.RawMessage `json:"subscription"`
		Alerts       json.RawMessage `json:"alerts"`
		Outbound     json.RawMessage `json:"outbound"`
		Cleanup      json.RawMessage `json:"cleanup"`
		SubToken     *string         `json:"subToken"`
		NodeTTL      *int            `json:"nodeTTL"`
	}
	if err := json.Unmarshal(body, &explicit); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if string(explicit.Cleanup) == "null" {
		writeError(w, http.StatusBadRequest, errors.New("cleanup must be an object; use enabled=false to disable it"))
		return
	}
	if string(explicit.Alerts) == "null" {
		writeError(w, http.StatusBadRequest, errors.New("alerts must be an object; use enabled=false to disable"))
		return
	}
	if string(explicit.Subscription) == "null" {
		writeError(w, http.StatusBadRequest, errors.New("subscription must be an object"))
		return
	}
	if len(explicit.Outbound) > 0 {
		if string(explicit.Outbound) == "null" {
			writeError(w, http.StatusBadRequest, errors.New("outbound must be an object; use empty CIDR lists to allow public addresses only"))
			return
		}
	}
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.cfgMu.Lock()
	settings := config.ToSettings(s.cfg)
	err = json.Unmarshal(body, &settings)
	if err != nil {
		s.cfgMu.Unlock()
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if settings.Outbound != nil && roleFromContext(r.Context()) != store.RoleAdmin &&
		(settings.Outbound.ProxyDNS != s.cfg.Outbound.ProxyDNS || settings.Outbound.FetchProxy != s.cfg.Outbound.FetchProxy || settings.Outbound.AllowInsecureProxyTLS != s.cfg.Outbound.AllowInsecureProxyTLS || !slices.Equal(settings.Outbound.ProxyAllowedCIDRs, s.cfg.Outbound.ProxyAllowedCIDRs) || !slices.Equal(settings.Outbound.FetchAllowedCIDRs, s.cfg.Outbound.FetchAllowedCIDRs)) {
		s.cfgMu.Unlock()
		writeError(w, http.StatusForbidden, errors.New("only administrators can change outbound permissions"))
		return
	}
	// Only an admin may set the subscription token. GET /api/config blanks it for
	// non-admin callers, so a legitimate non-admin round-trip always submits an
	// empty value; a non-empty one here is an attempt to overwrite the operator's
	// token (which would lock legitimate subscribers out). Ignore it rather than
	// 403 so a stale UI payload cannot break an otherwise-valid config save.
	if roleFromContext(r.Context()) != store.RoleAdmin {
		if settings.Engine != nil && *settings.Engine != s.cfg.Engine {
			s.cfgMu.Unlock()
			writeError(w, http.StatusForbidden, errors.New("only administrators can change the outbound engine"))
			return
		}
		currentSubscription := s.cfg.Subscription
		currentSubscription.UpdateIntervalHours = currentSubscription.IntervalHours()
		if settings.Subscription != nil && *settings.Subscription != currentSubscription {
			s.cfgMu.Unlock()
			writeError(w, http.StatusForbidden, errors.New("only administrators can change subscription metadata"))
			return
		}
		if settings.Alerts != nil && !settings.Alerts.Equal(s.cfg.Alerts) {
			s.cfgMu.Unlock()
			writeError(w, http.StatusForbidden, errors.New("only administrators can change alerts"))
			return
		}
		if !config.EqualListenerProfiles(settings.ListenerProfiles, s.cfg.Entry.Profiles) {
			s.cfgMu.Unlock()
			writeError(w, http.StatusForbidden, errors.New("only administrators can change listener profiles"))
			return
		}
		settings.SubToken = ""
		if settings.SubscriptionTemplates != nil && *settings.SubscriptionTemplates != s.cfg.SubscriptionTemplates {
			s.cfgMu.Unlock()
			writeError(w, http.StatusForbidden, errors.New("only administrators can change client templates"))
			return
		}
	}
	cfg := *s.cfg
	_ = config.ApplySettings(&cfg, settings)
	if explicit.SubToken != nil && roleFromContext(r.Context()) == store.RoleAdmin {
		cfg.Auth.SubToken = *explicit.SubToken
	}
	if explicit.NodeTTL != nil {
		cfg.Scheduler.NodeTTLS = *explicit.NodeTTL
	}
	for i := range cfg.Entry.Profiles {
		p := &cfg.Entry.Profiles[i]
		var old *config.ListenerProfile
		for j := range s.cfg.Entry.Profiles {
			o := &s.cfg.Entry.Profiles[j]
			if (p.ID != "" && p.ID == o.ProfileID()) || (p.ID == "" && p.Name == o.Name) {
				old = o
				break
			}
		}
		if old != nil {
			p.ID = old.ProfileID()
			p.LegacyScope = old.LegacyScope
			if old.ID == "" {
				p.LegacyScope = old.Name
			}
			for j := range p.APIKeys {
				k := &p.APIKeys[j]
				for _, prior := range old.APIKeys {
					if (k.ID != "" && k.ID == prior.ClientID(old.Name)) || (k.ID == "" && k.Name == prior.Name) {
						k.ID = prior.ClientID(old.Name)
						if k.Key == "" {
							prior.ID = prior.ClientID(old.Name)
							*k = prior
						}
						break
					}
				}
			}
			for _, prior := range old.APIKeys {
				if prior.KeyHash == "" {
					continue
				}
				present := false
				for _, k := range p.APIKeys {
					present = present || k.ID == prior.ClientID(old.Name)
				}
				if !present {
					prior.ID = prior.ClientID(old.Name)
					p.APIKeys = append(p.APIKeys, prior)
				}
			}
		} else if p.ID == "" {
			p.ID = uuid.NewString()
		}
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		s.cfgMu.Unlock()
		writeError(w, http.StatusBadRequest, err)
		return
	}
	for _, profile := range cfg.Entry.Profiles {
		if profile.SmartGroupID != "" {
			rec, err := s.selections().Get(r.Context(), profile.SmartGroupID)
			if err != nil || rec.Kind != "group" {
				s.cfgMu.Unlock()
				writeError(w, 400, errors.New("listener smartGroupId must reference an existing business group"))
				return
			}
		}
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
	requiresReload := s.restartRequired(&cfg)
	*s.cfg = cfg
	s.alertMonitor.Configure(cfg.Alerts)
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

// handleConfigReload re-applies live settings and reports pending process changes.
func (s *Server) handleConfigReload(w http.ResponseWriter, r *http.Request) {
	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
	s.cfgMu.RLock()
	cfg := *s.cfg
	onSave := s.onSave
	requiresReload := s.restartRequired(&cfg)
	s.cfgMu.RUnlock()
	if onSave != nil {
		if err := onSave(&cfg); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requiresReload": requiresReload})
}

func (s *Server) restartRequired(cfg *config.Config) bool {
	boot := s.startupConfig
	return s.restartPending || cfg.Mode != boot.Mode ||
		cfg.Engine != boot.Engine ||
		!config.EqualListenerProfiles(cfg.Entry.Profiles, boot.Entry.Profiles) ||
		cfg.Outbound.AllowInsecureProxyTLS != boot.Outbound.AllowInsecureProxyTLS ||
		cfg.Outbound.FetchProxy != boot.Outbound.FetchProxy ||
		cfg.Outbound.ProxyDNS != boot.Outbound.ProxyDNS ||
		!slices.Equal(cfg.Outbound.ProxyAllowedCIDRs, boot.Outbound.ProxyAllowedCIDRs) ||
		!slices.Equal(cfg.Outbound.FetchAllowedCIDRs, boot.Outbound.FetchAllowedCIDRs) ||
		cfg.Entry.HTTPPort != boot.Entry.HTTPPort ||
		cfg.Entry.SOCKSPort != boot.Entry.SOCKSPort ||
		cfg.Entry.EnableMultiPort != boot.Entry.EnableMultiPort ||
		(cfg.Entry.EnableMultiPort && (cfg.Entry.PortRangeStart != boot.Entry.PortRangeStart || cfg.Entry.PortRangeEnd != boot.Entry.PortRangeEnd)) ||
		cfg.Entry.BindAddress != boot.Entry.BindAddress ||
		cfg.Entry.AllowLan != boot.Entry.AllowLan ||
		cfg.EnableMetrics != boot.EnableMetrics ||
		cfg.GeoIPDatabase != boot.GeoIPDatabase ||
		cfg.EnableGeoIP != boot.EnableGeoIP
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
	// Deep-copy the reference fields redaction writes. `cfg := *s.cfg` is a
	// shallow copy, so cfg.Entry.APIKeys still aliases the live slice's backing
	// array; redacting in place would overwrite the real keys in the running
	// config (and, after a later save/reload, persist the placeholder to disk).
	cfg.Entry.APIKeys = append([]config.APIKeyConfig(nil), s.cfg.Entry.APIKeys...)
	cfg.Entry.Profiles = config.CloneListenerProfiles(s.cfg.Entry.Profiles)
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
	if imported.Alerts.URL == placeholder {
		redacted = append(redacted, "alerts.url")
	}
	for i, p := range imported.Entry.Profiles {
		for j, k := range p.APIKeys {
			if k.Key == placeholder || k.KeyHash == placeholder {
				redacted = append(redacted, fmt.Sprintf("entry.profiles[%d].api_keys[%d].key", i, j))
			}
		}
	}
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
		if imported.Entry.APIKeys[i].Key == placeholder || imported.Entry.APIKeys[i].KeyHash == placeholder {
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

	s.configApplyMu.Lock()
	defer s.configApplyMu.Unlock()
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
	s.alertMonitor.Configure(cfg.Alerts)
	s.restartPending = true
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
	if c.Alerts.URL != "" {
		c.Alerts.URL = placeholder
	}
	for i := range c.Entry.Profiles {
		for j := range c.Entry.Profiles[i].APIKeys {
			if c.Entry.Profiles[i].APIKeys[j].KeyHash != "" {
				c.Entry.Profiles[i].APIKeys[j].KeyHash = placeholder
			}
			if c.Entry.Profiles[i].APIKeys[j].Key != "" {
				c.Entry.Profiles[i].APIKeys[j].Key = placeholder
			}
		}
	}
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
		if c.Entry.APIKeys[i].KeyHash != "" {
			c.Entry.APIKeys[i].KeyHash = placeholder
		}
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
	buf, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	if len(buf) > maxRequestBody {
		return nil, fmt.Errorf("request body exceeds %d bytes", maxRequestBody)
	}
	return buf, nil
}
