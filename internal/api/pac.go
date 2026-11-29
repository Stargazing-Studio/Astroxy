package api

import (
	"errors"
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/pac"
)

func (s *Server) handlePAC(w http.ResponseWriter, r *http.Request) {
	token := s.subTokenValue()
	if token == "" || !subTokenMatches(r, token) {
		writeError(w, http.StatusUnauthorized, errSubTokenRequired)
		return
	}
	live, ok := s.entry.(interface{ ListenerStatus() entry.ListenerStatus })
	if !ok || s.entry.Disabled() {
		writeError(w, http.StatusServiceUnavailable, errors.New("PAC needs a running HTTP or mixed listener"))
		return
	}
	status := live.ListenerStatus()
	port := 0
	var rules []config.RuleConfig
	if name := r.URL.Query().Get("profile"); name != "" {
		for _, p := range status.Profiles {
			if p.Name == name && len(p.Ports) > 0 {
				port = p.Ports[0]
			}
		}
		for _, p := range s.startupConfig.Entry.Profiles {
			if p.Name == name {
				rules = p.Rules
			}
		}
	} else {
		if status.HTTP && s.startupConfig.Entry.HTTPPort > 0 {
			port = s.startupConfig.Entry.HTTPPort
		} else if len(status.MixedPorts) > 0 {
			port = status.MixedPorts[0]
		}
		s.cfgMu.RLock()
		rules = append([]config.RuleConfig(nil), s.cfg.Entry.Rules...)
		s.cfgMu.RUnlock()
	}
	if port == 0 {
		writeError(w, http.StatusBadRequest, errors.New("selected HTTP listener is not running"))
		return
	}
	body, err := pac.Generate(r.URL.Query().Get("host"), port, rules)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.Header().Set("Content-Disposition", `attachment; filename="astroxy.pac"`)
	w.Write([]byte(body))
}
