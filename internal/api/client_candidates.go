package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/subgrant"
)

func (s *Server) clientCandidates(r *http.Request, nodes []model.Proxy) ([]model.Proxy, error) {
	var client config.APIKeyConfig
	var listener *config.ListenerProfile
	known := false
	grant, _ := r.Context().Value(grantContextKey{}).(subgrant.Grant)
	s.cfgMu.RLock()
	keys, scope, keyErr := clientKeys(s.cfg, r.URL.Query().Get("profile"))
	if name := r.URL.Query().Get("profile"); name != "" {
		for _, p := range s.cfg.Entry.Profiles {
			if p.Name == name || p.ProfileID() == name {
				copy := p
				listener = &copy
				break
			}
		}
	}
	if grant.ClientID != "" {
		keys = &s.cfg.Entry.APIKeys
		listener = nil
		scope = "default"
		for _, p := range s.cfg.Entry.Profiles {
			for _, k := range p.APIKeys {
				if k.ClientID(p.Name) == grant.ClientID {
					copy := p.APIKeys
					keys = &copy
					scope = p.Name
					profileCopy := p
					listener = &profileCopy
				}
			}
		}
	}
	if keyErr == nil || grant.ClientID != "" {
		for _, k := range *keys {
			if grant.ClientID != "" && k.ClientID(scope) == grant.ClientID || grant.ClientID == "" && r.Header.Get("X-API-Key") != "" && k.Matches(r.Header.Get("X-API-Key")) {
				client = k
				client.ID = k.ClientID(scope)
				known = true
				break
			}
		}
	}

	s.cfgMu.RUnlock()
	if !known {
		listener = nil
	}
	if (grant.ClientID != "" || r.URL.Query().Get("profile") != "" && r.Header.Get("X-API-Key") != "") && !known {
		return nil, selection.ErrForbidden
	}
	if known && !client.Policy.Allows("distribute", time.Now()) {
		return nil, selection.ErrForbidden
	}
	if listener != nil && listener.SmartGroupID != "" {
		rec, err := s.selections().Get(r.Context(), listener.SmartGroupID)
		if err != nil {
			return nil, err
		}
		nodes, err = selection.Evaluate(r.Context(), nodes, rec.Spec, s.probes(), true, time.Now())
		if err != nil {
			return nil, err
		}
	}
	if known && client.Policy != nil && client.Policy.GroupID != "" {
		rec, err := s.selections().Get(r.Context(), client.Policy.GroupID)
		if err != nil {
			return nil, err
		}
		nodes, err = selection.Evaluate(r.Context(), nodes, rec.Spec, s.probes(), true, time.Now())
		if err != nil {
			return nil, err
		}
	}
	out := nodes[:0]
	for _, p := range nodes {
		if listener != nil && !listener.Matches(p) {
			continue
		}
		if len(p.AllowedClientIDs) > 0 && (!known || !slices.Contains(p.AllowedClientIDs, client.ClientID("default"))) {
			continue
		}
		if known && client.Policy != nil && !client.Policy.Selection.Matches(p, time.Now()) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}
