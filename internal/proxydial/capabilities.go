package proxydial

import "github.com/Stargazing-Studio/Astroxy/internal/model"

type Support struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

func ProbeSupport(p model.Proxy) Support {
	if Probeable(p) {
		return Support{Supported: true}
	}
	if p.Transport != nil {
		t := p.Transport
		switch p.Scheme {
		case model.SchemeVMess, model.SchemeVLESS, model.SchemeTrojan:
			if t.Network != "" && t.Network != "tcp" {
				return Support{Reason: "unsupported_transport"}
			}
		case model.SchemeSS:
			if t.Plugin != "" {
				return Support{Reason: "unsupported_plugin"}
			}
		}
		if p.Scheme == model.SchemeVLESS && t.Flow != "" {
			return Support{Reason: "unsupported_flow"}
		}
	}
	return Support{Reason: "unsupported_protocol"}
}

func ForwardSupport(p model.Proxy) Support {
	if Forwardable(p) {
		return Support{Supported: true}
	}
	if support := ProbeSupport(p); !support.Supported {
		return support
	}
	return Support{Reason: "probe_only"}
}
