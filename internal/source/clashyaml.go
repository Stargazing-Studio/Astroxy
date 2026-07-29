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
	if cipher, ok := p["cipher"].(string); ok && scheme == model.SchemeSS {
		// For SS we fold the cipher into Raw for later use by Clash output.
		rp.Raw = name + "|" + cipher
	}
	return rp, true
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
