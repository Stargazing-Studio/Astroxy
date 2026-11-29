package api

import (
	"errors"
	"net/url"
	"sort"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/singbox"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
)

type nodeCapabilities struct {
	Probe       proxydial.Support            `json:"probe"`
	Forward     proxydial.Support            `json:"forward"`
	Exports     map[string]proxydial.Support `json:"exports"`
	InsecureTLS bool                         `json:"insecureTLS"`
}

func exportSupport(p model.Proxy, format string) proxydial.Support {
	if format == "sing-box" {
		ok := singbox.Renderable(p)
		return proxydial.Support{Supported: ok, Reason: exportReason(ok)}
	}
	if format == "mihomo" {
		ok := clash.MihomoRenderable(p)
		return proxydial.Support{Supported: ok, Reason: exportReason(ok)}
	}
	if (format == "clash" && clash.Renderable(p)) || sub.Renderable(p, format) {
		return proxydial.Support{Supported: true}
	}
	return proxydial.Support{Reason: "unsupported_export"}
}

func exportReason(ok bool) string {
	if ok {
		return ""
	}
	return "unsupported_export"
}

func capabilitiesOf(p model.Proxy) nodeCapabilities {
	c := nodeCapabilities{Probe: proxydial.ProbeSupport(p), Forward: proxydial.ForwardSupport(p), Exports: map[string]proxydial.Support{}}
	c.InsecureTLS = p.Transport != nil && p.Transport.SkipCert
	for format := range knownFormats {
		c.Exports[format] = exportSupport(p, format)
	}
	return c
}

func validateCapability(q url.Values) error {
	v := q.Get("capability")
	if v == "" || v == "probe" || v == "forward" || strings.HasPrefix(v, "export:") && isKnownFormat(strings.TrimPrefix(v, "export:")) {
		return nil
	}
	return errors.New("invalid capability; use probe, forward or export:<format>")
}

func filterCapability(nodes []model.Proxy, capability string) []model.Proxy {
	return filterCapabilityEngine(nodes, capability, nil)
}

func filterCapabilityEngine(nodes []model.Proxy, capability string, engine proxydial.OutboundEngine) []model.Proxy {
	if capability == "" {
		return nodes
	}
	out := nodes[:0]
	for _, p := range nodes {
		ok := false
		switch capability {
		case "probe":
			ok = proxydial.Probeable(p) || proxydial.SupportedBy(engine, p)
		case "forward":
			ok = proxydial.Forwardable(p) || proxydial.SupportedBy(engine, p)
		default:
			ok = exportSupport(p, strings.TrimPrefix(capability, "export:")).Supported
		}
		if ok {
			out = append(out, p)
		}
	}
	return out
}

func exportFormats(c nodeCapabilities) []string {
	formats := []string{}
	for format, support := range c.Exports {
		if support.Supported {
			formats = append(formats, format)
		}
	}
	sort.Strings(formats)
	return formats
}
