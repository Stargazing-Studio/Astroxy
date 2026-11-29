package singbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/google/uuid"
)

const Version = "1.14.4"

func Outbound(p model.Proxy) (map[string]any, error) {
	if len(p.Relays) > 0 {
		return nil, errors.New("relay requires the complete outbound chain")
	}
	if p.Host == "" || p.Port < 1 || p.Port > 65535 {
		return nil, errors.New("invalid proxy address")
	}
	t := model.Transport{}
	if p.Transport != nil {
		t = *p.Transport
	}
	if t.Encryption != "" && t.Encryption != "none" {
		return nil, errors.New("VLESS encryption requires Xray")
	}
	if t.Network == "raw" || t.Network == "none" {
		t.Network = "tcp"
	}
	if t.Network == "websocket" {
		t.Network = "ws"
	}
	if t.Flow == "xtls-rprx-vision-udp443" {
		return nil, errors.New("Vision UDP443 requires Xray")
	}
	if t.Fingerprint == "unsafe" || t.Fingerprint == "randomizednoalpn" || strings.HasPrefix(t.Fingerprint, "hello") {
		return nil, errors.New("fingerprint requires Xray")
	}
	o := map[string]any{"type": p.Scheme, "server": p.Host, "server_port": p.Port}
	secure := t.TLS
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS:
		o["type"], o["username"], o["password"] = "http", p.Username, p.Password
		secure = secure || p.Scheme == model.SchemeHTTPS
	case model.SchemeSocks4, model.SchemeSocks5:
		if t.TLS {
			return nil, errors.New("SOCKS TLS cannot be represented by this exporter")
		}
		o["type"], o["version"] = "socks", strings.TrimPrefix(p.Scheme, "socks")
		o["username"], o["password"] = p.Username, p.Password
	case model.SchemeSS:
		o["type"], o["method"], o["password"] = "shadowsocks", t.Cipher, p.Password
		if t.Cipher == "" {
			o["method"] = "aes-256-gcm"
		}
		if t.Plugin != "" {
			return nil, errors.New("Shadowsocks plugin options require a compatible client mapping")
		}
	case model.SchemeVMess, model.SchemeVLESS, model.SchemeTUIC:
		id := p.Password
		if _, err := uuid.Parse(id); err != nil {
			if p.Scheme != model.SchemeVLESS || len(id) == 0 || len(id) > 30 {
				return nil, errors.New("invalid UUID")
			}
			id = uuid.NewSHA1(uuid.Nil, []byte(id)).String()
		}
		o["uuid"] = id
		if p.Scheme == model.SchemeVMess {
			o["security"] = "auto"
			if t.Cipher != "" {
				o["security"] = t.Cipher
			}
		}
		if p.Scheme == model.SchemeVLESS && t.Flow != "" {
			o["flow"] = t.Flow
		}
		if p.Scheme == model.SchemeTUIC {
			o["password"], secure = p.Username, true
		}
	case model.SchemeTrojan, model.SchemeAnyTLS, model.SchemeHysteria2:
		o["password"], secure = p.Password, true
		if p.Scheme == model.SchemeAnyTLS {
			if t.ClientID != "" {
				return nil, errors.New("AnyTLS client-id has no verified mapping")
			}
			o["min_idle_session"] = t.IdleSessions
		}
		if p.Scheme == model.SchemeHysteria2 {
			for field, value := range map[string]string{"up_mbps": t.Up, "down_mbps": t.Down} {
				if value == "" {
					continue
				}
				n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.ToLower(value), "mbps")))
				if err != nil || n <= 0 {
					return nil, fmt.Errorf("invalid %s", field)
				}
				o[field] = n
			}
			if t.Obfs != "" {
				o["obfs"] = map[string]any{"type": t.Obfs, "password": t.ObfsPassword}
			}
			if t.Ports != "" {
				ports := strings.Split(t.Ports, ",")
				for i, v := range ports {
					ports[i] = strings.ReplaceAll(strings.TrimSpace(v), "-", ":")
				}
				o["server_ports"] = ports
			}
		}
	default:
		return nil, errors.New("unsupported protocol")
	}
	if p.Scheme != model.SchemeHTTP && p.Scheme != model.SchemeHTTPS && p.Scheme != model.SchemeSocks4 && p.Scheme != model.SchemeSocks5 && p.Password == "" {
		return nil, errors.New("missing proxy credential")
	}
	if secure || t.PublicKey != "" {
		tls := map[string]any{"enabled": true, "insecure": t.SkipCert}
		if t.SNI != "" {
			tls["server_name"] = t.SNI
		}
		if len(t.ALPN) > 0 {
			tls["alpn"] = t.ALPN
		}
		if t.Fingerprint != "" || t.PublicKey != "" {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": t.Fingerprint}
		}
		if t.PublicKey != "" {
			tls["reality"] = map[string]any{"enabled": true, "public_key": t.PublicKey, "short_id": t.ShortID}
		}
		o["tls"] = tls
	}
	if t.SPX != "" {
		return nil, errors.New("Reality spiderX has no sing-box mapping")
	}
	if t.FastOpen {
		o["tcp_fast_open"] = true
	}
	if t.Network != "" && t.Network != "tcp" {
		if p.Scheme != model.SchemeVMess && p.Scheme != model.SchemeVLESS && p.Scheme != model.SchemeTrojan {
			return nil, errors.New("unsupported transport combination")
		}
		x := map[string]any{"type": t.Network}
		switch t.Network {
		case "ws":
			x["path"], x["headers"] = t.WSPath, t.WSHeaders
		case "grpc":
			x["service_name"] = t.GRPCService
		case "h2", "http":
			x["type"] = "http"
			opts := t.HTTPOpts
			if t.Network == "h2" {
				opts = t.H2Opts
			}
			if len(opts) == 0 {
				opts = map[string]any{"path": t.WSPath}
				if host := t.WSHeaders["Host"]; host != "" {
					opts["host"] = []string{host}
				}
			}
			for k, v := range opts {
				switch k {
				case "host", "method", "headers":
					x[k] = v
				case "path":
					switch v := v.(type) {
					case string:
						x[k] = v
					case []any:
						if len(v) != 1 {
							return nil, errors.New("multiple HTTP paths cannot be preserved")
						}
						x[k] = v[0]
					case []string:
						if len(v) != 1 {
							return nil, errors.New("multiple HTTP paths cannot be preserved")
						}
						x[k] = v[0]
					default:
						return nil, errors.New("invalid HTTP path")
					}
				default:
					return nil, fmt.Errorf("unsupported HTTP transport field %s", k)
				}
			}
		default:
			return nil, errors.New("unsupported transport")
		}
		o["transport"] = x
	}
	return o, nil
}

func Renderable(p model.Proxy) bool { _, err := Chain(p, "check"); return err == nil }

func Chain(p model.Proxy, tag string) ([]map[string]any, error) {
	if err := p.ValidateRelay(); err != nil {
		return nil, err
	}
	out := []map[string]any{}
	previous := ""
	for i, hop := range p.Relays {
		node, err := Outbound(hop.Proxy())
		if err != nil {
			return nil, err
		}
		name := fmt.Sprintf("%s/relay/%d", tag, i+1)
		node["tag"] = name
		if previous != "" {
			node["detour"] = previous
		}
		if hop.Scheme != model.SchemeHTTP && hop.Scheme != model.SchemeHTTPS && hop.Scheme != model.SchemeAnyTLS {
			node["network"] = "tcp"
		}
		out = append(out, node)
		previous = name
	}
	p.Relays = nil
	node, err := Outbound(p)
	if err != nil {
		return nil, err
	}
	node["tag"] = tag
	if previous != "" {
		node["detour"] = previous
		if p.Scheme != model.SchemeHTTP && p.Scheme != model.SchemeHTTPS && p.Scheme != model.SchemeAnyTLS {
			node["network"] = "tcp"
		}
	}
	out = append(out, node)
	return out, nil
}

func Generate(nodes []model.Proxy, template map[string]any) ([]byte, error) {
	config := map[string]any{
		"log":      map[string]any{"level": "warn"},
		"dns":      map[string]any{"servers": []any{map[string]any{"type": "local", "tag": "local"}}},
		"inbounds": []any{map[string]any{"type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 7890}},
		"route":    map[string]any{"final": "ASTROXY", "default_domain_resolver": "local"},
	}
	for k, v := range template {
		config[k] = v
	}
	outbounds := []any{map[string]any{"type": "direct", "tag": "DIRECT"}}
	tags := []string{}
	for i, p := range nodes {
		name := p.Name
		if name == "" {
			name = fmt.Sprintf("%s %s:%d", p.Scheme, p.Host, p.Port)
		}
		tag := fmt.Sprintf("%s #%d", name, i+1)
		chain, err := Chain(p, tag)
		if err != nil {
			return nil, fmt.Errorf("node %s: %w", p.ID, err)
		}
		for _, o := range chain {
			outbounds = append(outbounds, o)
		}
		tags = append(tags, tag)
	}
	if len(tags) == 0 {
		config["route"] = map[string]any{"rules": []any{map[string]any{"action": "reject"}}, "final": "DIRECT", "default_domain_resolver": "local"}
	} else {
		outbounds = append(outbounds, map[string]any{"type": "selector", "tag": "ASTROXY", "outbounds": tags, "default": tags[0]})
	}
	config["outbounds"] = outbounds
	return json.MarshalIndent(config, "", "  ")
}
