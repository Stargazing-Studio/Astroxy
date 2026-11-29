package source

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// ClashYAML fetches a Clash/Mihomo subscription YAML and extracts proxy nodes.
// It supports the common types: http, socks5, ss (shadowsocks), vmess, trojan.
type ClashYAML struct {
	Name_   string
	URL     string
	Fetcher Fetcher
}

// Name returns the configured source name.
func (s *ClashYAML) Name() string { return s.Name_ }

// Fetch downloads the subscription and parses the proxies section.
func (s *ClashYAML) Fetch(ctx context.Context) ([]model.RawProxy, error) {
	if s.Fetcher == nil {
		return nil, ErrNoFetcher
	}
	body, err := s.Fetcher.Fetch(ctx, s.URL)
	if err != nil {
		return nil, err
	}
	return ParseClashYAML(body, s.Name_)
}

// clashConfig models the subset of the Clash YAML we care about.
type clashConfig struct {
	Proxies []map[string]any `yaml:"proxies"`
}

// ParseClashYAML is the pure parser for Clash subscription bodies.
func ParseClashYAML(body []byte, sourceName string) ([]model.RawProxy, error) {
	var cfg clashConfig
	if err := yaml.Unmarshal(body, &cfg); err != nil {
		return nil, fmt.Errorf("clash yaml: %w", err)
	}
	var out []model.RawProxy
	byName := map[string]map[string]any{}
	for _, p := range cfg.Proxies {
		if name, _ := p["name"].(string); name != "" {
			byName[name] = p
		}
	}
	for _, p := range cfg.Proxies {
		rp, ok := clashProxyToRaw(p)
		if !ok {
			continue
		}
		visited := map[string]bool{}
		if name, _ := p["name"].(string); name != "" {
			visited[name] = true
		}
		current := p
		for {
			parent, _ := current["dialer-proxy"].(string)
			if parent == "" {
				break
			}
			if visited[parent] || len(rp.Relays) >= 2 {
				return nil, fmt.Errorf("clash relay cycle or more than two intermediate hops")
			}
			visited[parent] = true
			candidate, exists := byName[parent]
			if !exists {
				return nil, fmt.Errorf("clash relay %q is not a concrete proxy", parent)
			}
			raw, ok := clashProxyToRaw(candidate)
			if !ok {
				return nil, fmt.Errorf("unsupported clash relay %q", parent)
			}
			rp.Relays = append([]model.RelayHop{{Name: parent, Host: raw.Host, Port: raw.Port, Scheme: raw.Scheme, Username: raw.Username, Password: raw.Password, Transport: raw.Transport}}, rp.Relays...)
			current = candidate
		}
		if err := (model.Proxy{Relays: rp.Relays, Host: rp.Host, Port: rp.Port, Scheme: rp.Scheme, Username: rp.Username, Password: rp.Password, Transport: rp.Transport}).ValidateRelay(); err != nil {
			return nil, err
		}
		out = append(out, rp)
	}
	return out, nil
}

// clashProxyToRaw converts a single proxy map to a RawProxy.
func clashProxyToRaw(p map[string]any) (model.RawProxy, bool) {
	name, _ := p["name"].(string)
	typ, _ := p["type"].(string)
	server, _ := p["server"].(string)
	port := toInt(p["port"])
	if server == "" || port <= 0 {
		return model.RawProxy{}, false
	}
	scheme := clashTypeToScheme(typ)
	if scheme == "" {
		return model.RawProxy{}, false
	}
	rp := model.RawProxy{
		Host:   server,
		Port:   port,
		Scheme: scheme,
		Raw:    name,
	}
	// TUIC carries its uuid as the primary credential (Password) and the
	// password as the username; all other schemes use the conventional
	// username/password keys, with vmess/vless folding the uuid into Password.
	switch scheme {
	case model.SchemeTUIC:
		if u, ok := p["uuid"].(string); ok {
			rp.Password = u
		}
		if pw, ok := p["password"].(string); ok {
			rp.Username = pw
		}
	default:
		if u, ok := p["username"].(string); ok {
			rp.Username = u
		}
		if pw, ok := p["password"].(string); ok {
			rp.Password = pw
		}
		// vmess/vless store the uuid under the "uuid" key; fold it into Password
		// so it flows through the same credential channel as the v2base64 parser.
		if u, ok := p["uuid"].(string); ok && rp.Password == "" &&
			(scheme == model.SchemeVMess || scheme == model.SchemeVLESS) {
			rp.Password = u
		}
	}
	// Capture the full transport so the Clash builder can re-emit it faithfully.
	// Only ss/vmess/vless/trojan/hy2/anytls/tuic carry transport metadata the
	// builder can't reconstruct from the base fields; for other schemes the
	// builder emits the standard fields.
	switch scheme {
	case model.SchemeSS:
		rp.Transport = ssTransport(p)
	case model.SchemeVMess:
		rp.Transport = vmessTransport(p)
	case model.SchemeVLESS:
		rp.Transport = vlessTransport(p)
	case model.SchemeTrojan:
		rp.Transport = trojanTransport(p)
	case model.SchemeHysteria2:
		rp.Transport = hy2Transport(p)
	case model.SchemeAnyTLS:
		rp.Transport = anytlsTransport(p)
	case model.SchemeTUIC:
		rp.Transport = tuicTransport(p)
	}
	return rp, true
}

// vmessTransport reads the vmess transport fields from a Clash proxy map into
// a Transport. It captures network, ws-opts, grpc-opts, tls, sni/servername,
// skip-cert-verify, and http-opts/h2-opts (raw) so the builder re-emits them.
func vmessTransport(p map[string]any) *model.Transport {
	t := &model.Transport{}
	if v, ok := p["network"].(string); ok {
		t.Network = v
	}
	if v, ok := p["tls"].(bool); ok {
		t.TLS = v
	}
	if v, ok := p["skip-cert-verify"].(bool); ok {
		t.SkipCert = v
	}
	// servername is the canonical Clash key; older configs use sni.
	if v, ok := p["servername"].(string); ok && v != "" {
		t.SNI = v
	} else if v, ok := p["sni"].(string); ok && v != "" {
		t.SNI = v
	}
	if ws, ok := p["ws-opts"].(map[string]any); ok {
		if v, ok := ws["path"].(string); ok {
			t.WSPath = v
		}
		if h, ok := ws["headers"].(map[string]any); ok {
			t.WSHeaders = make(map[string]string, len(h))
			for k, v := range h {
				if s, ok := v.(string); ok {
					t.WSHeaders[k] = s
				}
			}
		}
	}
	if grpc, ok := p["grpc-opts"].(map[string]any); ok {
		if v, ok := grpc["grpc-service-name"].(string); ok {
			t.GRPCService = v
		}
	}
	if v, ok := p["http-opts"].(map[string]any); ok {
		t.HTTPOpts = v
	}
	if v, ok := p["h2-opts"].(map[string]any); ok {
		t.H2Opts = v
	}
	return t
}

// ssTransport reads the ss cipher, password and plugin fields from a Clash
// proxy map. Clash stores cipher/password at the top level; plugins under
// plugin / plugin-opts.
func ssTransport(p map[string]any) *model.Transport {
	t := &model.Transport{}
	if v, ok := p["cipher"].(string); ok {
		t.Cipher = v
	}
	if v, ok := p["plugin"].(string); ok {
		t.Plugin = v
	}
	if v, ok := p["plugin-opts"].(map[string]any); ok {
		t.PluginOpts = v
	}
	return t
}

// applyTLSBase copies the TLS/SNI/skip-cert-verify/alpn fields shared by
// tls-bearing schemes (vless, trojan, hy2, anytls, tuic) off a Clash proxy map.
func applyTLSBase(t *model.Transport, p map[string]any) {
	if v, ok := p["tls"].(bool); ok {
		t.TLS = v
	}
	if v, ok := p["sni"].(string); ok {
		t.SNI = v
	} else if v, ok := p["servername"].(string); ok {
		t.SNI = v
	}
	if v, ok := p["skip-cert-verify"].(bool); ok {
		t.SkipCert = v
	}
	if alpn, ok := p["alpn"].([]any); ok {
		t.ALPN = make([]string, 0, len(alpn))
		for _, a := range alpn {
			if s, ok := a.(string); ok {
				t.ALPN = append(t.ALPN, s)
			}
		}
	}
}

// hy2Transport reads the Hysteria 2 fields from a Clash proxy map. The password
// is captured at the top level by clashProxyToRaw; here we keep the transport
// knobs (sni, skip-cert-verify, up/down, obfs, obfs-password, alpn, ports,
// fast-open) so the builder re-emits them.
func hy2Transport(p map[string]any) *model.Transport {
	t := &model.Transport{}
	applyTLSBase(t, p)
	if v, ok := p["up"].(string); ok {
		t.Up = v
	}
	if v, ok := p["down"].(string); ok {
		t.Down = v
	}
	if v, ok := p["obfs"].(string); ok {
		t.Obfs = v
	}
	if v, ok := p["obfs-password"].(string); ok {
		t.ObfsPassword = v
	}
	if v, ok := p["ports"].(string); ok {
		t.Ports = v
	}
	if v, ok := p["fast-open"].(bool); ok {
		t.FastOpen = v
	}
	return t
}

// anytlsTransport reads the anyTLS fields from a Clash proxy map: the shared
// TLS base plus the anytls-specific clientid / idle-sessions.
func anytlsTransport(p map[string]any) *model.Transport {
	t := &model.Transport{}
	applyTLSBase(t, p)
	if v, ok := p["client-id"].(string); ok {
		t.ClientID = v
	} else if v, ok := p["clientid"].(string); ok {
		t.ClientID = v
	}
	if v := toInt(p["idle-sessions"]); v > 0 {
		t.IdleSessions = v
	}
	return t
}

// tuicTransport reads the TUIC fields from a Clash proxy map: the shared TLS
// base (sni/skip-cert-verify/alpn). The uuid and password are captured at the
// top level by clashProxyToRaw, so they are NOT read here.
func tuicTransport(p map[string]any) *model.Transport {
	t := &model.Transport{}
	applyTLSBase(t, p)
	return t
}

// trojanTransport reads the trojan fields from a Clash proxy map: the shared TLS
// base (sni/skip-cert-verify/alpn) plus the optional network/ws-opts/grpc-opts
// that trojan (trojan-go / trojan over websocket / grpc) can carry. The password
// is captured at the top level by clashProxyToRaw, so it is NOT read here.
func trojanTransport(p map[string]any) *model.Transport {
	t := &model.Transport{}
	applyTLSBase(t, p)
	if v, ok := p["network"].(string); ok {
		t.Network = v
	}
	if ws, ok := p["ws-opts"].(map[string]any); ok {
		if v, ok := ws["path"].(string); ok {
			t.WSPath = v
		}
		if h, ok := ws["headers"].(map[string]any); ok {
			t.WSHeaders = make(map[string]string, len(h))
			for k, v := range h {
				if s, ok := v.(string); ok {
					t.WSHeaders[k] = s
				}
			}
		}
	}
	if grpc, ok := p["grpc-opts"].(map[string]any); ok {
		if v, ok := grpc["grpc-service-name"].(string); ok {
			t.GRPCService = v
		}
	}
	return t
}

// vlessTransport reads the vless + reality fields from a Clash proxy map. It
// captures the shared TLS base (sni/skip-cert-verify/alpn), the network/ws-opts/
// grpc-opts used by vless transports, and the reality fields (public-key /
// short-id / spider-x / fingerprint / flow). The uuid lives at the top level
// (folded into Password by clashProxyToRaw), so it is NOT read here.
func vlessTransport(p map[string]any) *model.Transport {
	t := &model.Transport{}
	if opts, ok := p["xhttp-opts"].(map[string]any); ok {
		t.XHTTPOpts = opts
	}
	if encryption, ok := p["encryption"].(string); ok && encryption != "none" {
		t.Encryption = encryption
	}
	applyTLSBase(t, p)
	if v, ok := p["network"].(string); ok {
		t.Network = v
	}
	if v, ok := p["flow"].(string); ok {
		t.Flow = v
	}
	// reality block: reality-opts.public-key / short-id / spider-x, plus the
	// top-level client-fingerprint. Clash/mihomo spellings both covered.
	if r, ok := p["reality-opts"].(map[string]any); ok {
		if v, ok := r["public-key"].(string); ok {
			t.PublicKey = v
		}
		if v, ok := r["short-id"].(string); ok {
			t.ShortID = v
		}
		if v, ok := r["spider-x"].(string); ok {
			t.SPX = v
		}
	}
	if v, ok := p["client-fingerprint"].(string); ok {
		t.Fingerprint = v
	}
	// ws / grpc transports reuse the vmess transport fields.
	if ws, ok := p["ws-opts"].(map[string]any); ok {
		if v, ok := ws["path"].(string); ok {
			t.WSPath = v
		}
		if h, ok := ws["headers"].(map[string]any); ok {
			t.WSHeaders = make(map[string]string, len(h))
			for k, v := range h {
				if s, ok := v.(string); ok {
					t.WSHeaders[k] = s
				}
			}
		}
	}
	if grpc, ok := p["grpc-opts"].(map[string]any); ok {
		if v, ok := grpc["grpc-service-name"].(string); ok {
			t.GRPCService = v
		}
	}
	return t
}

// clashTypeToScheme maps a Clash node type to our scheme constants.
func clashTypeToScheme(t string) string {
	switch strings.ToLower(t) {
	case "http":
		return model.SchemeHTTP
	case "socks5":
		return model.SchemeSocks5
	case "ss":
		return model.SchemeSS
	case "vmess":
		return model.SchemeVMess
	case "trojan":
		return model.SchemeTrojan
	case "hysteria2", "hy2":
		return model.SchemeHysteria2
	case "anytls":
		return model.SchemeAnyTLS
	case "vless":
		return model.SchemeVLESS
	case "tuic":
		return model.SchemeTUIC
	default:
		return ""
	}
}

// toInt extracts an int from yaml numeric fields that may arrive as int or string.
func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case uint64:
		return int(n)
	case float64:
		return int(n)
	case string:
		if x, err := strconv.Atoi(n); err == nil {
			return x
		}
	}
	return 0
}
