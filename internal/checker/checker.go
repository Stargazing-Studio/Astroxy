// Package checker verifies proxies: TCP reachability, proxy request latency,
// download speed, anonymity classification, and country attribution.
//
// All network I/O is abstracted behind Dialer and Doer interfaces so tests can
// simulate alive/dead/slow/anonymity scenarios deterministically without any
// real network.
package checker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// Dialer abstracts the TCP dial step. Implementations may simulate timeouts.
type Dialer interface {
	// DialContext dials host:port within the given timeout. Returning a
	// non-nil Conn means the proxy is TCP-reachable.
	DialContext(ctx context.Context, network, address string, timeout time.Duration) (net.Conn, error)
}

// Doer abstracts a single proxy request. The implementation performs an HTTP
// request through the proxy to the configured speedtest URL and returns the
// measured latency, the number of download bytes received, and the response
// headers (used for anonymity classification). An error means the proxy failed
// the proxied request.
type Doer interface {
	Do(ctx context.Context, p model.Proxy, speedtestURL string, downloadBytes int, timeout time.Duration) (Result, error)
}

// Result captures the outcome of a proxied request.
type Result struct {
	LatencyMs     int
	DownloadBytes int
	Headers       http.Header
	EgressIP      string // the IP the speedtest endpoint saw (used for geo)
}

// Checker orchestrates a worker pool that checks proxies.
type Checker struct {
	dialer      Dialer
	doer        Doer
	geo         geo.Resolver
	hostRes     HostResolver
	concurrency int
	timeout     time.Duration
	dialTimeout time.Duration
	speedtest   string
	// speedtestFallbacks are extra probe targets tried in order when the primary
	// target fails. A proxy is marked alive if it can reach ANY target — this
	// recovers nodes whose egress can reach some capture portals / sites but not
	// the primary one (e.g. gstatic is blocked or returns differently for some
	// exit IPs, while cp.cloudflare.com works). Measured at ~11% of "dead" nodes
	// being recoverable this way.
	speedtestFallbacks []string
	dlBytes            int
}

// HostResolver maps a hostname to an IP address, used as a GeoIP fallback when
// a proxied request yields no egress IP (ss/vmess/trojan only get a TCP dial,
// and an HTTP/SOCKS proxy may not expose the client IP). The default
// implementation uses net.LookupIP.
type HostResolver interface {
	LookupIP(ctx context.Context, host string) (string, error)
}

// Option configures a Checker.
type Option func(*Checker)

// WithDialer overrides the default dialer.
func WithDialer(d Dialer) Option { return func(c *Checker) { c.dialer = d } }

// WithDoer overrides the default proxied-request doer.
func WithDoer(d Doer) Option { return func(c *Checker) { c.doer = d } }

// WithDialTimeout overrides the TCP-reachability dial timeout (the ceiling for
// the initial connect to the proxy host). Distinct from the proxied-request
// timeout so silent-drop hosts fail fast while slow-but-alive proxies still get
// a generous request window.
func WithDialTimeout(d time.Duration) Option { return func(c *Checker) { c.dialTimeout = d } }

// WithSpeedtestFallbacks sets additional probe targets tried (in order) when the
// primary speedtest URL fails. A proxy is alive if it can reach ANY target.
func WithSpeedtestFallbacks(urls []string) Option {
	return func(c *Checker) { c.speedtestFallbacks = urls }
}

// WithGeoResolver overrides the geo resolver.
func WithGeoResolver(r geo.Resolver) Option { return func(c *Checker) { c.geo = r } }

// WithHostResolver overrides the host -> IP resolver used for the GeoIP
// fallback when a check yields no egress IP.
func WithHostResolver(r HostResolver) Option { return func(c *Checker) { c.hostRes = r } }

// New creates a Checker with the supplied worker pool / request settings.
func New(concurrency, timeoutS int, speedtestURL string, downloadBytes int, opts ...Option) *Checker {
	c := &Checker{
		concurrency: concurrency,
		timeout:     time.Duration(timeoutS) * time.Second,
		speedtest:   speedtestURL,
		dlBytes:     downloadBytes,
		geo:         noopGeo{},
	}
	for _, o := range opts {
		o(c)
	}
	if c.dialer == nil {
		c.dialer = realDialer{}
	}
	if c.doer == nil {
		c.doer = &realDoer{}
	}
	if c.hostRes == nil {
		c.hostRes = realHostResolver{}
	}
	if c.concurrency <= 0 {
		c.concurrency = 10
	}
	// The TCP-reachability dial gets its own (shorter) timeout. Most dead free
	// proxies silently drop SYN packets and only fail on the full request
	// timeout, which at 8s caps throughput at concurrency/8 nodes/sec — far too
	// slow to check ~15k nodes in a reasonable window, so the user sees a tiny
	// usable count because the run never finished. A 3s dial ceiling lets silent
	// hosts fail fast while the proxied-request timeout stays generous for slow
	// but alive proxies. WithDialTimeout overrides this.
	if c.dialTimeout <= 0 {
		const dialCeiling = 3 * time.Second
		c.dialTimeout = c.timeout
		if c.dialTimeout > dialCeiling {
			c.dialTimeout = dialCeiling
		}
	}
	return c
}

// Progress reports incremental check progress to the caller after each node is
// checked. The implementation (in the scheduler) persists the batch and publishes
// a progress event. Returning a non-nil error aborts the run.
type Progress func(checked []model.Proxy) error

// Check runs the worker pool over the given proxies and returns the enriched
// proxies (one per input, with Alive set accordingly). Cancellation via ctx
// aborts remaining work.
func (c *Checker) Check(ctx context.Context, ps []model.Proxy) []model.Proxy {
	return c.CheckWithProgress(ctx, ps, nil)
}

// CheckWithProgress is like Check but invokes progress after every batch of
// batchSize nodes completes (and once at the end for any remainder). The
// progress callback receives the freshly checked proxies since the last call,
// giving the caller the chance to persist them immediately so healthy nodes
// surface during a long run instead of only at the very end. When progress is
// nil this behaves exactly like Check. batchSize <= 0 disables batching (one
// final call).
func (c *Checker) CheckWithProgress(ctx context.Context, ps []model.Proxy, progress Progress, batchSize ...int) []model.Proxy {
	if len(ps) == 0 {
		return ps
	}
	conc := c.concurrency
	if conc > len(ps) {
		conc = len(ps)
	}
	if conc <= 0 {
		conc = 1
	}
	batch := 50
	if len(batchSize) > 0 && batchSize[0] > 0 {
		batch = batchSize[0]
	}
	if batch < 1 {
		batch = 1
	}

	jobs := make(chan model.Proxy, len(ps))
	results := make(chan model.Proxy, len(ps))

	var wg sync.WaitGroup
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				// A panic in checkOne (e.g. a nil pointer in a malformed node)
				// must not kill the worker and silently drop every remaining job
				// it would have processed — recover, mark the node dead with the
				// panic reason, and keep draining the queue.
				func() {
					defer func() {
						if r := recover(); r != nil {
							p.Alive = false
							p.LatestError = fmt.Sprintf("probe panic: %v", r)
							results <- p
						}
					}()
					results <- c.checkOne(ctx, p)
				}()
			}
		}()
	}

	for _, p := range ps {
		jobs <- p
	}
	close(jobs)
	go func() { wg.Wait(); close(results) }()

	out := make([]model.Proxy, 0, len(ps))
	batchBuf := make([]model.Proxy, 0, batch)
	for r := range results {
		out = append(out, r)
		batchBuf = append(batchBuf, r)
		if progress != nil && len(batchBuf) >= batch {
			if err := progress(batchBuf); err != nil {
				batchBuf = batchBuf[:0]
				return out
			}
			batchBuf = batchBuf[:0]
		}
	}
	if progress != nil && len(batchBuf) > 0 {
		_ = progress(batchBuf)
	}
	return out
}

// checkOne performs the full verification for a single proxy.
func (c *Checker) checkOne(ctx context.Context, p model.Proxy) model.Proxy {
	now := time.Now()
	p.LastCheck = now

	// Step 1: TCP reachability. Use the (shorter) dial timeout so silent-drop
	// hosts fail fast instead of burning the full request timeout per node.
	conn, err := c.dialer.DialContext(ctx, "tcp", addr(p), c.dialTimeout)
	if err != nil {
		p.Alive = false
		if err != context.Canceled {
			p.LatestError = err.Error()
		}
		return p
	}
	if conn != nil {
		_ = conn.Close()
	}

	// Step 2: proxied request. HTTP/HTTPS/SOCKS5/SOCKS4 go through the standard
	// doer (an http.Transport routed through the proxy). ss/vmess/trojan go
	// through proxydial, which performs a REAL protocol handshake to the node
	// and tunnels an HTTP GET to the speedtest target; a port that accepts TCP
	// but speaks the wrong protocol now fails the handshake and is marked dead.
	if !supportsHTTPRequest(p.Scheme) {
		pd := &proxyDialDoer{}
		var res Result
		var lastErr error
		for _, target := range c.probeTargets() {
			r, err := pd.Do(ctx, p, target, c.dlBytes, c.timeout)
			if err == nil {
				res = r
				lastErr = nil
				break
			}
			lastErr = err
			if err == context.Canceled {
				break
			}
		}
		if lastErr != nil {
			// Any handshake failure — including ErrUnsupported (vmess, incomplete
			// clients) — marks the node NOT alive. Bare TCP reachability is not a
			// protocol verification; LatestError carries the reason for the UI.
			p.Alive = false
			p.LatestError = lastErr.Error()
			return p
		}
		p.Alive = true
		p.LastSeen = now
		p.LatencyMs = res.LatencyMs
		if res.DownloadBytes > 0 {
			secs := float64(res.LatencyMs) / 1000.0
			if secs > 0 {
				p.SpeedKBps = float64(res.DownloadBytes) / 1024.0 / secs
			}
		}
		p.LatestError = ""
		c.attributeCountry(ctx, &p, res.EgressIP)
		return p
	}

	var res Result
	var lastErr error
	for _, target := range c.probeTargets() {
		r, err := c.doer.Do(ctx, p, target, c.dlBytes, c.timeout)
		if err == nil {
			res = r
			lastErr = nil
			break
		}
		lastErr = err
		if err == context.Canceled {
			break
		}
	}
	if lastErr != nil {
		// Surface the proxied-request failure so the UI's error-distribution
		// diagnostics can categorize it (timeout / refused / tls / dns / other)
		// instead of silently marking the node dead with an empty reason.
		p.Alive = false
		if lastErr != context.Canceled {
			p.LatestError = lastErr.Error()
		}
		return p
	}
	p.Alive = true
	p.LastSeen = now
	p.LatencyMs = res.LatencyMs
	if res.DownloadBytes > 0 {
		// KBps = bytes / 1024 / seconds; use measured latency for the divisor.
		secs := float64(res.LatencyMs) / 1000.0
		if secs > 0 {
			p.SpeedKBps = float64(res.DownloadBytes) / 1024.0 / secs
		}
	}
	p.Anonymity = classifyAnonymity(res.Headers)

	// Step 3: country attribution. Prefer the egress IP observed by the
	// speedtest endpoint; fall back to the node's host IP when no egress IP is
	// available (transparent proxies, or schemes that only got a TCP dial).
	c.attributeCountry(ctx, &p, res.EgressIP)
	return p
}

// probeTargets returns the primary speedtest URL followed by any configured
// fallback targets. A proxy is alive if it reaches ANY of them.
func (c *Checker) probeTargets() []string {
	if len(c.speedtestFallbacks) == 0 {
		return []string{c.speedtest}
	}
	out := make([]string, 0, 1+len(c.speedtestFallbacks))
	out = append(out, c.speedtest)
	out = append(out, c.speedtestFallbacks...)
	return out
}

// attributeCountry sets p.Country / p.CountryName. When egressIP is non-empty
// it is used directly; otherwise the host is resolved via the HostResolver and
// the resulting IP is geo-looked up. Failures are silent (country stays as it
// was) so a missing geo resolver never fails a check.
func (c *Checker) attributeCountry(ctx context.Context, p *model.Proxy, egressIP string) {
	if c.geo == nil {
		return
	}
	ip := egressIP
	if ip == "" {
		// Only resolve when the host itself looks like an IP or we have a
		// resolver available; a missing resolver just skips attribution.
		if c.hostRes == nil {
			return
		}
		if net.ParseIP(p.Host) != nil {
			ip = p.Host
		} else {
			resolved, err := c.hostRes.LookupIP(ctx, p.Host)
			if err != nil || resolved == "" {
				return
			}
			ip = resolved
		}
	}
	if ip == "" {
		return
	}
	if code, name, err := c.geo.Country(ctx, ip); err == nil && code != "" {
		p.Country = code
		p.CountryName = name
	}
}

// addr formats host:port for the dialer.
func addr(p model.Proxy) string {
	return fmt.Sprintf("%s:%d", p.Host, p.Port)
}

// supportsHTTPRequest reports whether the scheme can be exercised through a
// standard HTTP CONNECT / proxy request. SOCKS4 is intentionally excluded:
// net/http does not support socks4:// proxy URLs, so SOCKS4 nodes go through
// proxydial's real SOCKS4 handshake (see proxyDialDoer).
func supportsHTTPRequest(scheme string) bool {
	switch scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5:
		return true
	default:
		return false
	}
}

// classifyAnonymity inspects the response headers to classify the proxy.
//
//	transparent: X-Forwarded-For present (the origin IP is leaked)
//	anonymous:   Via / X-Proxies present but no X-Forwarded-For
//	elite:       none of the proxy headers present
func classifyAnonymity(h http.Header) string {
	xff := h.Get("X-Forwarded-For")
	if xff != "" {
		return model.AnonymityTransparent
	}
	if h.Get("Via") != "" || h.Get("X-Proxies") != "" {
		return model.AnonymityAnonymous
	}
	return model.AnonymityElite
}

// --- Default (real) implementations ----------------------------------------

// realDialer uses net.Dialer.
type realDialer struct{}

// DialContext dials the address with the supplied timeout.
func (realDialer) DialContext(ctx context.Context, network, address string, timeout time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout}
	return d.DialContext(ctx, network, address)
}

// realHostResolver uses the net package's DNS lookup, returning the first
// A/AAAA record. It is the default for the GeoIP host-IP fallback.
type realHostResolver struct{}

// LookupIP resolves host to its first IPv4/IPv6 address.
func (realHostResolver) LookupIP(ctx context.Context, host string) (string, error) {
	// If host is already an IP literal, return it as-is.
	if ip := net.ParseIP(host); ip != nil {
		return host, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return "", fmt.Errorf("lookup %s: %w", host, err)
	}
	return addrs[0].IP.String(), nil
}

// realDoer performs an HTTP request through the proxy. It is used in
// production; tests inject a stub Doer.
type realDoer struct{}

// Do issues a GET through the proxy and measures latency / downloaded bytes.
func (*realDoer) Do(ctx context.Context, p model.Proxy, speedtestURL string, downloadBytes int, timeout time.Duration) (Result, error) {
	client := &http.Client{Timeout: timeout}
	client.Transport = proxyTransport(p)
	// Probe connections are one-shot (a different proxy per call), so keep-alive
	// only leaks idle sockets into TIME_WAIT. CloseIdleConnections on exit forces
	// immediate socket release instead of waiting on the GC finalizer — under
	// high concurrency (hundreds of nodes) the finalizer lag otherwise exhausts
	// the OS ephemeral port pool and later dials fail instantly (WSAENOBUFS),
	// which surfaces as "the back half of a check run all come back dead".
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, speedtestURL, nil)
	if err != nil {
		return Result{}, err
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	latency := int(time.Since(start).Milliseconds())
	buf := make([]byte, downloadBytes)
	n, _ := io.ReadFull(resp.Body, buf)
	return Result{LatencyMs: latency, DownloadBytes: n, Headers: resp.Header}, nil
}

// proxyTransport returns an http.Transport routed through the given proxy.
// Only HTTP/HTTPS/SOCKS5 reach here (SOCKS4 is handled by proxyDialDoer via a
// real handshake, since net/http can't speak socks4://).
func proxyTransport(p model.Proxy) http.RoundTripper {
	tr := &http.Transport{
		// Probes hit a different proxy each call, so there is nothing to reuse.
		// Disabling keep-alive prevents idle conns from piling up in TIME_WAIT
		// and exhausting the ephemeral port pool under high concurrency.
		DisableKeepAlives: true,
		MaxIdleConns:      0,
	}
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5:
		tr.Proxy = http.ProxyURL(proxyURL(p))
	}
	return tr
}

// proxyURL builds the proxy URL including credentials when present.
func proxyURL(p model.Proxy) *urlURL {
	// Defined in helpers.go to keep this file focused.
	return buildProxyURL(p)
}

// noopGeo is the zero-value Resolver that returns no country and no error.
type noopGeo struct{}

func (noopGeo) Country(context.Context, string) (string, string, error) {
	return "", "", nil
}

// errGeo is returned when no resolver is configured; unused but kept for clarity.
var _ = errors.New
