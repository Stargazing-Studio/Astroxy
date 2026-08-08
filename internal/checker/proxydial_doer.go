package checker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

// proxyDialDoer is a Doer for ss/vmess/trojan. It uses proxydial to establish a
// real protocol handshake to the node and address the speedtest target, then
// issues an HTTP GET through the tunnel to measure latency, download bytes and
// (for geo) the egress IP. A handshake failure (bad cipher, wrong uuid, TLS
// fail, node not speaking the protocol) surfaces as an error so the node is
// marked NOT alive rather than falsely alive.
//
// For vmess transports this package does not implement (grpc/h2) proxydial
// returns proxydial.ErrUnsupported; the caller falls back to a best-effort
// TCP-dial+alive-only path with a LatestError note (never a full pass).
type proxyDialDoer struct {
	// targetHost lets tests pin the probe target (e.g. an in-process server).
	// When empty the speedtest URL's host:port is used.
	targetHost string
}

// Do performs a real handshake to the node and proxies an HTTP GET for
// speedtestURL through it, returning the measured Result.
func (d *proxyDialDoer) Do(ctx context.Context, p model.Proxy, speedtestURL string, downloadBytes int, timeout time.Duration) (Result, error) {
	target := d.targetHost
	if target == "" {
		tu, err := httpURLHostPort(speedtestURL)
		if err != nil {
			return Result{}, fmt.Errorf("probe: bad speedtest url: %w", err)
		}
		target = tu
	}
	dialer, err := proxydial.New(p)
	if err != nil {
		return Result{}, fmt.Errorf("probe: %w", err)
	}
	// Bound the whole handshake. The caller's ctx is the long-lived check-run
	// context with no deadline, so without this a node that accepts TCP but
	// never completes its protocol handshake (common for misbehaving SOCKS4/ss/
	// trojan nodes) blocks io.ReadFull / tls.HandshakeContext forever — hanging
	// a worker and stalling the check (observed: 24 nodes stuck for 10+ min).
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	start := time.Now()
	conn, err := dialer.Dial(ctx, p, target)
	if err != nil {
		return Result{}, fmt.Errorf("probe: handshake: %w", err)
	}
	defer conn.Close()
	if timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, speedtestURL, nil)
	if err != nil {
		return Result{}, err
	}
	if err := writeHTTPRequest(conn, req); err != nil {
		return Result{}, fmt.Errorf("probe: write request: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return Result{}, fmt.Errorf("probe: read response: %w", err)
	}
	defer resp.Body.Close()
	latency := int(time.Since(start).Milliseconds())
	buf := make([]byte, downloadBytes)
	n, _ := io.ReadFull(resp.Body, buf)
	return Result{
		LatencyMs:     latency,
		DownloadBytes: n,
		Headers:       resp.Header,
		EgressIP:      egressIPFromResponse(resp),
	}, nil
}

// httpURLHostPort extracts host:port from an http(s) URL, defaulting to 80/443.
func httpURLHostPort(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if host == "" {
		return "", fmt.Errorf("no host in %q", rawURL)
	}
	return net.JoinHostPort(host, port), nil
}

// writeHTTPRequest writes a minimal HTTP/1.1 GET to w using the request URL.
func writeHTTPRequest(w io.Writer, req *http.Request) error {
	path := req.URL.RequestURI()
	if path == "" {
		path = "/"
	}
	host := req.URL.Host
	if host == "" {
		host = req.Host
	}
	if _, err := fmt.Fprintf(w, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\nUser-Agent: astroxy-probe\r\n\r\n", path, host); err != nil {
		return err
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
		for i := 0; i < len(v); i++ {
			if v[i] == ',' {
				return v[:i]
			}
		}
		return v
	}
	return ""
}

// unsupported reports whether err is a proxydial "not implemented" error.
func unsupported(err error) bool {
	return errors.Is(err, proxydial.ErrUnsupported)
}
