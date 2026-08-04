package source

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/proxypool/proxypool/internal/model"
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
		return nil, fmt.Errorf("no fetcher configured")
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
	for _, p := range cfg.Proxies {
		rp, ok := clashProxyToRaw(p)
		if !ok {
			continue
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
	if u, ok := p["username"].(string); ok {
		rp.Username = u
	}
	if pw, ok := p["password"].(string); ok {
		rp.Password = pw
	}
	// vmess stores the uuid under the "uuid" key; fold it into Password so it
	// flows through the same credential channel as the v2base64 parser.
	if u, ok := p["uuid"].(string); ok && rp.Password == "" && scheme == model.SchemeVMess {
		rp.Password = u
	}
	// Capture the full transport so the Clash builder can re-emit it faithfully.
	// Only ss/vmess carry transport metadata the builder can't reconstruct from
	// the base fields; for other schemes the builder emits the standard fields.
	switch scheme {
	case model.SchemeSS:
		rp.Transport = ssTransport(p)
	case model.SchemeVMess:
		rp.Transport = vmessTransport(p)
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
