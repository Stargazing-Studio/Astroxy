package clash

import (
	"errors"
	"fmt"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

const MihomoVersion = "1.19.34"

func mihomoNode(p model.Proxy) (node, error) {
	if p.Host == "" || p.Port < 1 || p.Port > 65535 {
		return node{}, errors.New("invalid proxy address")
	}
	t := model.Transport{}
	if p.Transport != nil {
		t = *p.Transport
	}
	switch p.Scheme {
	case model.SchemeVMess, model.SchemeVLESS, model.SchemeTUIC:
		if _, err := uuid.Parse(p.Password); err != nil {
			return node{}, errors.New("invalid UUID")
		}
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5:
	case model.SchemeSS, model.SchemeTrojan, model.SchemeHysteria2, model.SchemeAnyTLS:
		if p.Password == "" {
			return node{}, errors.New("missing proxy credential")
		}
	default:
		return node{}, errors.New("unsupported protocol")
	}
	if t.Network == "" {
		t.Network = "tcp"
	}
	if t.Network != "tcp" && t.Network != "ws" && t.Network != "grpc" && t.Network != "h2" && t.Network != "http" {
		return node{}, errors.New("unsupported transport")
	}
	if p.Scheme == model.SchemeAnyTLS && t.ClientID != "" {
		return node{}, errors.New("unverified AnyTLS client-id mapping")
	}
	p.Transport = &t
	n, ok := buildNode(p, 0)
	if !ok {
		return node{}, errors.New("unsupported protocol")
	}
	if p.Scheme == model.SchemeHTTP || p.Scheme == model.SchemeHTTPS || p.Scheme == model.SchemeSocks5 {
		n.TLS = t.TLS || p.Scheme == model.SchemeHTTPS
		n.SkipCertVerify, n.SNIClash = t.SkipCert, t.SNI
	}
	if p.Scheme == model.SchemeTrojan {
		n.SNI = ""
		n.SNIClash = t.SNI
	}
	return n, nil
}

func MihomoRenderable(p model.Proxy) bool { _, err := mihomoChain(p, "check"); return err == nil }

func mihomoChain(p model.Proxy, name string) ([]node, error) {
	if err := p.ValidateRelay(); err != nil {
		return nil, err
	}
	out := []node{}
	previous := ""
	for i, hop := range p.Relays {
		n, err := mihomoNode(hop.Proxy())
		if err != nil {
			return nil, err
		}
		n.Name = fmt.Sprintf("%s/relay/%d", name, i+1)
		n.DialerProxy = previous
		out = append(out, n)
		previous = n.Name
	}
	p.Relays = nil
	n, err := mihomoNode(p)
	if err != nil {
		return nil, err
	}
	n.Name = name
	n.DialerProxy = previous
	out = append(out, n)
	return out, nil
}

func GenerateMihomo(ps []model.Proxy, template map[string]any) ([]byte, error) {
	config := map[string]any{"mixed-port": 7890, "allow-lan": false, "mode": "rule", "log-level": "warning", "rules": []string{"MATCH,ASTROXY"}}
	for k, v := range template {
		config[k] = v
	}
	proxies := []node{}
	names := []string{}
	for i, p := range ps {
		name := p.Name
		if name == "" {
			name = fmt.Sprintf("%s %s:%d", p.Scheme, p.Host, p.Port)
		}
		name = fmt.Sprintf("%s #%d", name, i+1)
		chain, err := mihomoChain(p, name)
		if err != nil {
			return nil, fmt.Errorf("node %s: %w", p.ID, err)
		}
		proxies = append(proxies, chain...)
		names = append(names, name)
	}
	if len(names) == 0 {
		names = []string{"REJECT"}
	}
	config["proxies"] = proxies
	config["proxy-groups"] = []any{map[string]any{"name": "ASTROXY", "type": "select", "proxies": names}}
	return yaml.Marshal(config)
}
