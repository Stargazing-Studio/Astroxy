package source

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/proxypool/proxypool/internal/model"
)

// V2Base64 decodes a base64-encoded subscription blob (one URI per line) and
// extracts SS / VMess / Trojan nodes. The VMess URI uses base64-JSON; SS and
// Trojan use userinfo@host:port.
type V2Base64 struct {
	Name_   string
	URL     string
	Scheme  string
	Fetcher Fetcher
}

// Name returns the configured source name.
func (s *V2Base64) Name() string { return s.Name_ }

// Fetch downloads and decodes the subscription blob.
func (s *V2Base64) Fetch(ctx context.Context) ([]model.RawProxy, error) {
	if s.Fetcher == nil {
		return nil, fmt.Errorf("no fetcher configured")
	}
	body, err := s.Fetcher.Fetch(ctx, s.URL)
	if err != nil {
		return nil, err
	}
	return ParseV2Base64(body, s.Name_)
}

// ParseV2Base64 is the pure decoder shared with tests. It accepts the raw
// (possibly base64-encoded) subscription body.
func ParseV2Base64(body []byte, sourceName string) ([]model.RawProxy, error) {
	decoded, err := decodeBase64(body)
	if err != nil {
		// Some subscriptions are already plaintext URI lines; fall back.
		decoded = body
	}
	var out []model.RawProxy
	for _, line := range strings.Split(string(decoded), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if rp, ok := parseV2URI(line); ok {
			out = append(out, rp)
		}
	}
	return out, nil
}

// decodeBase64 tries standard and URL-safe base64, possibly with line breaks.
// It returns the original body unchanged if decoding fails.
func decodeBase64(body []byte) ([]byte, error) {
	// Strip whitespace/newlines that often wrap subscription payloads.
	clean := make([]byte, 0, len(body))
	for _, b := range body {
		if b == '\n' || b == '\r' || b == ' ' || b == '\t' {
			continue
		}
		clean = append(clean, b)
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if out, err := enc.DecodeString(string(clean)); err == nil {
			return out, nil
		}
	}
	return nil, fmt.Errorf("not base64")
}

// parseV2URI parses a single ss://, vmess:// or trojan:// URI.
func parseV2URI(uri string) (model.RawProxy, bool) {
	switch {
	case strings.HasPrefix(uri, "ss://"):
		return parseSS(uri)
	case strings.HasPrefix(uri, "vmess://"):
		return parseVmess(uri)
	case strings.HasPrefix(uri, "trojan://"):
		return parseTrojan(uri)
	default:
		return model.RawProxy{}, false
	}
}

// parseSS handles the two common SS encodings:
//   ss://base64(method:password)@host:port#name
//   ss://method:password@host:port#name
func parseSS(uri string) (model.RawProxy, bool) {
	body := strings.TrimPrefix(uri, "ss://")
	// Strip fragment (#name).
	if idx := strings.Index(body, "#"); idx >= 0 {
		body = body[:idx]
	}
	// Strip query string if any.
	if idx := strings.Index(body, "?"); idx >= 0 {
		body = body[:idx]
	}
	if at := strings.LastIndex(body, "@"); at >= 0 {
		userinfo := body[:at]
		hostport := body[at+1:]
		host, port, err := splitHostPort(hostport)
		if err != nil {
			return model.RawProxy{}, false
		}
		p, _ := strconv.Atoi(port)
		if p <= 0 {
			return model.RawProxy{}, false
		}
		method, password := decodeSSUserinfo(userinfo)
		return model.RawProxy{
			Host:     host,
			Port:     p,
			Scheme:   model.SchemeSS,
			Password: password,
			Username: method, // SS uses method as the first userinfo field
			Raw:      uri,
		}, true
	}
	return model.RawProxy{}, false
}

// decodeSSUserinfo decodes the userinfo of an ss:// URL. The userinfo is either
// plain "method:password" or base64("method:password").
func decodeSSUserinfo(ui string) (method, password string) {
	if dec, err := base64.RawStdEncoding.DecodeString(ui); err == nil {
		ui = string(dec)
	} else if dec, err := base64.StdEncoding.DecodeString(ui); err == nil {
		ui = string(dec)
	}
	if idx := strings.Index(ui, ":"); idx >= 0 {
		return ui[:idx], ui[idx+1:]
	}
	return ui, ""
}

// parseTrojan parses trojan://password@host:port URI.
func parseTrojan(uri string) (model.RawProxy, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Host == "" {
		return model.RawProxy{}, false
	}
	host, portStr, err := splitHostPort(u.Host)
	if err != nil {
		return model.RawProxy{}, false
	}
	port, _ := strconv.Atoi(portStr)
	if port <= 0 {
		return model.RawProxy{}, false
	}
	return model.RawProxy{
		Host:     host,
		Port:     port,
		Scheme:   model.SchemeTrojan,
		Password: u.User.Username(),
		Raw:      uri,
	}, true
}

// parseVmess parses vmess://base64(json) URIs.
func parseVmess(uri string) (model.RawProxy, bool) {
	body := strings.TrimPrefix(uri, "vmess://")
	if idx := strings.Index(body, "#"); idx >= 0 {
		body = body[:idx]
	}
	dec, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		dec, err = base64.RawStdEncoding.DecodeString(body)
		if err != nil {
			return model.RawProxy{}, false
		}
	}
	var v map[string]any
	if err := jsonUnmarshal(dec, &v); err != nil {
		return model.RawProxy{}, false
	}
	host, _ := v["add"].(string)
	port := toInt(v["port"])
	if host == "" || port <= 0 {
		return model.RawProxy{}, false
	}
	return model.RawProxy{
		Host:     host,
		Port:     port,
		Scheme:   model.SchemeVMess,
		Password: asString(v["id"]),
		Raw:      uri,
	}, true
}
