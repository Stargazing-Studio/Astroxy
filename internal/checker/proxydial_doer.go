package checker

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

type proxyDialDoer struct{ targetHost string }

func (d *proxyDialDoer) client(p model.Proxy, timeout time.Duration) *http.Client {
	tr := &http.Transport{DisableKeepAlives: true, ForceAttemptHTTP2: false}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if d.targetHost != "" {
			address = d.targetHost
		}
		return proxydial.DialContext(ctx, p, address)
	}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (d *proxyDialDoer) Probe(ctx context.Context, p model.Proxy, target string, timeout time.Duration) (Result, error) {
	client := d.client(p, timeout)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Result{}, err
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if err = probeStatusError(resp); err != nil {
		return Result{}, err
	}
	if err = validateProbeResponse(req, resp); err != nil {
		return Result{}, err
	}
	if err = validateExpectedResponse(ctx, req, resp); err != nil {
		return Result{}, err
	}
	return Result{LatencyMs: max(1, int(time.Since(start).Milliseconds())), StatusCode: resp.StatusCode, Headers: resp.Header, EgressIP: egressIPFromResponse(resp)}, nil
}

func (d *proxyDialDoer) Measure(ctx context.Context, p model.Proxy, target string, downloadBytes int, timeout time.Duration) (int, error) {
	client := d.client(p, timeout)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if err = probeStatusError(resp); err != nil {
		return 0, err
	}
	n, err := io.CopyN(io.Discard, resp.Body, int64(downloadBytes))
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	return int(n), err
}

func httpURLHostPort(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("invalid HTTP URL %q", raw)
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

func writeHTTPRequest(w io.Writer, req *http.Request) error { return req.Write(w) }

func validateProbeResponse(req *http.Request, resp *http.Response) error {
	if req.URL.Path == "/generate_204" && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("probe: expected 204, received %d", resp.StatusCode)
	}
	return nil
}

// egressIPFromResponse extracts the client IP as seen by the speedtest
// endpoint from common echo headers (best-effort; the host-IP fallback covers
// the no-egress case).
func egressIPFromResponse(resp *http.Response) string {
	for _, h := range []string{"CF-Connecting-IP", "X-Real-IP", "X-Forwarded-For"} {
		v := resp.Header.Get(h)
		if v == "" {
			continue
		}
		first, _, _ := strings.Cut(v, ",")
		if ip := validIP(strings.TrimSpace(first)); ip != "" {
			return ip
		}
	}
	return ""
}
