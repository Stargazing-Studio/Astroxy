package checker

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

// EgressProber captures the proxy's EXIT IP as seen by an echo endpoint, by
// tunnelling a small HTTP GET through the proxy and parsing the client IP from
// the response. It is called only on nodes already confirmed alive, after the
// liveness probe and before country attribution.
//
// "Exit IP" is the IP the wider internet observes for traffic leaving the proxy
// — NOT the proxy node's own host:port. A node in DE can egress through a US
// upstream, and only the exit IP yields the correct country. The liveness probe
// targets (generate_204 / trace) don't reliably echo the client IP in a header,
// so a dedicated echo request is needed. The host-IP fallback in attributeCountry
// covers nodes whose egress can't be captured (echo endpoint unreachable, parse
// failure). See internal/geo for the offline MMDB that turns the IP into a
// country — no online IP/country service is used.
type EgressProber interface {
	Egress(ctx context.Context, p model.Proxy, echoURL string, timeout time.Duration) (string, error)
}

const (
	// egressReadBufSize caps the bytes read from an echo endpoint. A trace
	// response is ~300 bytes; 4 KiB is a safe cap that still bounds the read on
	// a misbehaving endpoint.
	egressReadBufSize = 4096

	// echoBodyParse* are the body keys parseEgressIP recognises.
	echoBodyKeyIPTrace = "ip=" // Cloudflare cdn-cgi/trace `ip=<addr>` line
	echoBodyKeyIPJSON = "ip"
	echoBodyKeyOrigin = "origin"
)

// captureEgressIP tries each echo endpoint in order through the prober and
// returns the first successfully parsed exit IP. It returns "" when the prober
// does not implement EgressProber or every endpoint fails — the caller then
// falls back to the node host IP. The check-run context is the parent (no
// deadline); each attempt is bounded by timeout.
func captureEgressIP(ctx context.Context, prober Prober, p model.Proxy, echoURLs []string, timeout time.Duration) string {
	ep, ok := prober.(EgressProber)
	if !ok || len(echoURLs) == 0 {
		return ""
	}
	for _, u := range echoURLs {
		if u == "" {
			continue
		}
		ip, err := ep.Egress(ctx, p, u, timeout)
		if err == nil && ip != "" {
			return ip
		}
	}
	return ""
}

// (*realDoer).Egress GETs echoURL through the proxy (HTTP/HTTPS/SOCKS5 via
// net/http's transport) and parses the exit IP from a small snippet of the body.
// The body is capped at 4 KiB — echo endpoints return a one-line trace or a bare
// IP, never more. Keep-alives are disabled for the same port-pool reason as Probe.
func (d *realDoer) Egress(ctx context.Context, p model.Proxy, echoURL string, timeout time.Duration) (string, error) {
	client := &http.Client{Timeout: timeout}
	client.Transport = proxyTransport(p)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, echoURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	// A trace response is ~300 bytes; egressReadBufSize is a safe cap that still
	// bounds the read on a misbehaving endpoint.
	body, err := io.ReadAll(io.LimitReader(resp.Body, egressReadBufSize))
	if err != nil {
		return "", err
	}
	if ip := parseEgressIP(body); ip != "" {
		return ip, nil
	}
	// Some echo endpoints put the IP in a response header (Cloudflare sets
	// CF-Connecting-IP on its own responses); try that before giving up.
	if ip := egressIPFromResponse(resp); ip != "" {
		return ip, nil
	}
	return "", fmt.Errorf("egress: no ip in %s", echoURL)
}

// (*proxyDialDoer).Egress tunnels a GET to echoURL through the proxy via a real
// protocol handshake (ss/vmess/trojan/socks4/vless), then parses the exit IP from
// the response body. It mirrors Probe's transport setup but reads a body snippet
// instead of discarding it.
func (d *proxyDialDoer) Egress(ctx context.Context, p model.Proxy, echoURL string, timeout time.Duration) (string, error) {
	target := d.targetHost
	if target == "" {
		tu, err := httpURLHostPort(echoURL)
		if err != nil {
			return "", fmt.Errorf("egress: bad echo url: %w", err)
		}
		target = tu
	}
	dialer, err := proxydial.New(p)
	if err != nil {
		return "", fmt.Errorf("egress: %w", err)
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	conn, err := dialer.Dial(ctx, p, target)
	if err != nil {
		return "", fmt.Errorf("egress: handshake: %w", err)
	}
	defer conn.Close()
	if timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, echoURL, nil)
	if err != nil {
		return "", err
	}
	if err := writeHTTPRequest(conn, req); err != nil {
		return "", fmt.Errorf("egress: write request: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return "", fmt.Errorf("egress: read response: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, egressReadBufSize))
	if err != nil {
		return "", err
	}
	if ip := parseEgressIP(body); ip != "" {
		return ip, nil
	}
	if ip := egressIPFromResponse(resp); ip != "" {
		return ip, nil
	}
	return "", fmt.Errorf("egress: no ip in %s", echoURL)
}

// parseEgressIP extracts a client IP from an echo-endpoint response body. It
// handles the formats the configured echo endpoints return:
//
//   - Cloudflare cdn-cgi/trace: an `ip=1.2.3.4` line among `key=value` lines.
//   - checkip.amazonaws.com / api.ipify.org: a bare `1.2.3.4\n` body.
//   - httpbin.org/ip / ipinfo.io: JSON `{"origin":"1.2.3.4"}` / `{"ip":"..."}`.
//
// It validates every candidate with net.ParseIP so a garbled line can never
// yield a non-IP string to the geo resolver.
func parseEgressIP(body []byte) string {
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		// trace "ip=<addr>"
		if bytes.HasPrefix(line, []byte(echoBodyKeyIPTrace)) {
			if ip := validIP(strings.TrimSpace(string(line[len(echoBodyKeyIPTrace):]))); ip != "" {
				return ip
			}
		}
		// JSON {"ip":"..."} / {"origin":"..."}
		if i := bytes.Index(line, []byte(`"`+echoBodyKeyIPJSON+`"`)); i >= 0 {
			if ip := jsonStrValue(line[i:]); ip != "" {
				if v := validIP(ip); v != "" {
					return v
				}
			}
		}
		if i := bytes.Index(line, []byte(`"`+echoBodyKeyOrigin+`"`)); i >= 0 {
			if ip := jsonStrValue(line[i:]); ip != "" {
				if v := validIP(ip); v != "" {
					return v
				}
			}
		}
	}
	// Bare-IP body (checkip/ipify).
	if ip := validIP(strings.TrimSpace(string(body))); ip != "" {
		return ip
	}
	return ""
}

// jsonStrValue extracts the quoted string value following a JSON key prefix like
// `"ip"` or `"origin"`: it finds the next `:`, skips spaces and the opening
// quote, and returns the contents up to the closing quote. It is a tolerant
// scan (not a full JSON parse) because echo bodies are tiny and well-formed.
func jsonStrValue(afterKey []byte) string {
	ci := bytes.IndexByte(afterKey, ':')
	if ci < 0 {
		return ""
	}
	rest := afterKey[ci+1:]
	// Skip spaces.
	for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
		rest = rest[1:]
	}
	q := bytes.IndexByte(rest, '"')
	if q < 0 {
		return ""
	}
	rest = rest[q+1:]
	end := bytes.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return string(rest[:end])
}

// validIP returns s when it parses as a non-nil IP literal, else "".
func validIP(s string) string {
	if ip := net.ParseIP(s); ip != nil {
		return s
	}
	return ""
}
