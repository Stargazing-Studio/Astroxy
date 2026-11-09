package source

import (
	"bufio"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// ListParser parses plain "host:port" and "host:port type" text pages. Lines
// starting with '#' are treated as comments. The optional second column maps
// to a scheme (socks4/socks5/http/https); when missing the default Scheme is
// used. This is a pure function of input text, so tests drive it directly.
type ListParser struct {
	Name_   string
	URL     string
	Scheme  string
	Fetcher Fetcher
}

// Name returns the configured source name.
func (s *ListParser) Name() string { return s.Name_ }

// Fetch downloads the page and parses it into raw proxies.
func (s *ListParser) Fetch(ctx context.Context) ([]model.RawProxy, error) {
	if s.Fetcher == nil {
		return nil, ErrNoFetcher
	}
	body, err := s.Fetcher.Fetch(ctx, s.URL)
	if err != nil {
		return nil, err
	}
	return ParseList(string(body), s.Scheme, s.Name_), nil
}

// ParseList is the pure parser shared with tests. It accepts the raw text, the
// default scheme to apply when the line has no scheme column, and the source
// name used to tag the RawProxy.Source field (kept in Raw for traceability).
func ParseList(body, defaultScheme, sourceName string) []model.RawProxy {
	if defaultScheme == "" {
		defaultScheme = model.SchemeHTTP
	}
	var out []model.RawProxy
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rp, ok := parseListLine(line, defaultScheme)
		if !ok {
			continue
		}
		if sourceName != "" {
			// Keep source attribution in Raw so downstream layers can tag it.
			if rp.Raw == "" {
				rp.Raw = line
			}
		}
		out = append(out, rp)
	}
	return out
}

// parseListLine parses one "host:port [scheme]" entry.
func parseListLine(line, defaultScheme string) (model.RawProxy, bool) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return model.RawProxy{}, false
	}
	hostPort := fields[0]
	if strings.Contains(hostPort, "://") {
		return parseV2URI(line)
	}
	host, portStr, err := splitHostPort(hostPort)
	if err != nil {
		return model.RawProxy{}, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return model.RawProxy{}, false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return model.RawProxy{}, false
	}
	scheme := defaultScheme
	if len(fields) >= 2 {
		if s := normalizeScheme(fields[1]); s != "" {
			scheme = s
		}
	}
	return model.RawProxy{
		Host:   host,
		Port:   port,
		Scheme: scheme,
		Raw:    line,
	}, true
}

// splitHostPort splits "host:port" without requiring net.SplitHostPort's IPv6
// semantics; proxy lists are almost always IPv4 or hostnames.
func splitHostPort(s string) (string, string, error) {
	// Trim surrounding brackets for IPv6 literals like [::1]:8080.
	if strings.HasPrefix(s, "[") {
		idx := strings.Index(s, "]")
		if idx < 0 {
			return "", "", fmt.Errorf("bad ipv6")
		}
		host := s[1:idx]
		rest := s[idx+1:]
		if !strings.HasPrefix(rest, ":") {
			return "", "", fmt.Errorf("missing port")
		}
		return host, rest[1:], nil
	}
	idx := strings.LastIndex(s, ":")
	if idx < 0 {
		return "", "", fmt.Errorf("missing port")
	}
	return s[:idx], s[idx+1:], nil
}

// normalizeScheme maps loose tokens to canonical schemes. Returns "" for
// unknown tokens so the caller can keep the default.
func normalizeScheme(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "http":
		return model.SchemeHTTP
	case "https":
		return model.SchemeHTTPS
	case "socks4":
		return model.SchemeSocks4
	case "socks5":
		return model.SchemeSocks5
	case "ss":
		return model.SchemeSS
	case "vmess":
		return model.SchemeVMess
	case "trojan":
		return model.SchemeTrojan
	case "socks":
		return model.SchemeSocks5
	default:
		return ""
	}
}
