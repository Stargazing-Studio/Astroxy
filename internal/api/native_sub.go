package api

import (
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/clienttemplate"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/singbox"
)

func (s *Server) nativeSubscription(w http.ResponseWriter, r *http.Request, ps []model.Proxy, format string) bool {
	if format != "sing-box" && format != "mihomo" {
		return false
	}
	s.cfgMu.RLock()
	templates := s.cfg.SubscriptionTemplates
	s.cfgMu.RUnlock()
	raw := templates.SingBox
	if format == "mihomo" {
		raw = templates.Mihomo
	}
	template, err := clienttemplate.Parse(format, raw)
	var out []byte
	version, contentType, filename := singbox.Version, "application/json; charset=utf-8", "astroxy-sing-box.json"
	if err == nil {
		if format == "sing-box" {
			out, err = singbox.Generate(ps, template)
		} else {
			out, err = clash.GenerateMihomo(ps, template)
			version, contentType, filename = clash.MihomoVersion, "text/yaml; charset=utf-8", "astroxy-mihomo.yaml"
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return true
	}
	w.Header().Set("Content-Type", contentType)
	subscriptionHeaders(w, "Astroxy", filename, s.subscriptionMetadataFor(r))
	w.Header().Set("X-Astroxy-Client-Version", format+"/"+version)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	return true
}
