// Package checker verifies proxies through a multi-phase pipeline: TCP
// reachability, connectivity probe (with multi-target fallbacks), download
// speed, anonymity classification, exit-IP geo attribution, and offline
// IP-quality scoring.
//
// The phases run in SEPARATE steps so a slow or truncated download can never
// flip a reachable node back to dead, and so the exit IP used for country +
// IP-quality attribution is the one the proxy actually egresses with (captured
// by tunnelling a GET to an echo endpoint through the node), not the node's
// host IP. IP-quality scoring (ASN / VPN CIDR / Tor, via internal/ipquality)
// runs last and only on the exit IP of an already-confirmed-alive node.
//
// All network I/O is abstracted behind Dialer, Prober, and Measurer interfaces
// so tests can simulate alive/dead/slow/anonymity scenarios deterministically
// without any real network.
package checker

import (
	"context"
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

// Prober abstracts the connectivity check: a single proxied request with NO
// body download, used to decide alive/dead. Returning a non-nil error means the
// proxy could not relay a request to the target; headers/egress IP are captured
// for anonymity + geo attribution. This is intentionally separate from Measurer
// so a speed-test failure (slow download, short read) can never flip a
// reachable node back to dead.
type Prober interface {
	Probe(ctx context.Context, p model.Proxy, targetURL string, timeout time.Duration) (Result, error)
}

// Measurer abstracts the speed measurement: downloading downloadBytes through
// an already-confirmed-reachable proxy to gauge KBps. A non-nil error means the
// speed is unknown (SpeedKBps stays 0) — it MUST NOT be interpreted as dead.
// The caller has already proved reachability via Prober.
type Measurer interface {
	Measure(ctx context.Context, p model.Proxy, targetURL string, downloadBytes int, timeout time.Duration) (int, error)
}

// Result captures the outcome of a connectivity probe.
type Result struct {
	LatencyMs int
	Headers   http.Header
	EgressIP  string // the IP the probe target saw (used for geo)
}

// Checker orchestrates a worker pool that checks proxies.
type Checker struct {
	dialer      Dialer
	prober      Prober
	measurer    Measurer
	geo         geo.Resolver
	hostRes     HostResolver
	concurrency int
	timeout     time.Duration
	dialTimeout time.Duration
	// probeTimeout bounds the connectivity probe (Step 2). It is a fraction of
	// the full request timeout so a reachable-but-slow node is declared alive
	// quickly without waiting on a body download that may never complete; the
	// rest of the budget is reserved for the optional speed measurement.
	probeTimeout time.Duration
	speedtest    string
	// speedtestFallbacks are extra probe targets tried in order when the primary
	// target fails. A proxy is marked alive if it can reach ANY target — this
	// recovers nodes whose egress can reach some capture portals / sites but not
	// the primary one (e.g. gstatic is blocked or returns differently for some
	// exit IPs, while cp.cloudflare.com works). Measured at ~11% of "dead" nodes
	// being recoverable this way.
	speedtestFallbacks []string
	dlBytes            int
	// echoURLs are HTTP endpoints that echo the caller's IP (Cloudflare
	// cdn-cgi/trace, ipify, …). After a node is confirmed alive, ONE small GET to
	// each (in order) is tunnelled through the proxy to capture the EXIT IP for
	// country attribution — the node host IP is only a fallback. Empty = skip the
	// egress step entirely (country falls back to the node host IP).
	echoURLs []string
	// echoTimeout bounds each egress GET. It is a fraction of the request
	// timeout so a slow echo endpoint can't stall the worker past its budget.
	echoTimeout time.Duration
	// quality scores the exit IP (after liveness) against offline IP-quality
	// databases (ASN + VPN CIDR + Tor). nil = skip quality scoring.
	quality QualityEvaluator
}

// QualityEvaluator scores an IP's quality (0-100 + type label) using offline
// databases only. It is the internal/ipquality.Evaluator interface, redeclared
// here so the checker does not import ipquality directly (avoids a cycle risk
// and keeps the checker testable with a stub).
type QualityEvaluator interface {
	Evaluate(ctx context.Context, ip string) QualityResult
}

// QualityResult is the quality outcome the checker attaches to a node. It
// mirrors internal/ipquality.Quality but is redeclared here to keep the
// checker decoupled from the ipquality package.
type QualityResult struct {
	Score int
	Type  string
	ASN   int
	Org   string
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

// WithDoer overrides BOTH the prober and the measurer with a single object that
// implements both interfaces (the real doers do). Kept as a convenience for
// tests that stub a single fake "doer"; production wiring uses WithProber /
// WithMeasurer separately. Panics at construction if d does not implement both.
func WithDoer(d any) Option {
	return func(c *Checker) {
		c.prober = d.(Prober)
		c.measurer = d.(Measurer)
	}
}

// WithProber overrides the connectivity prober.
func WithProber(p Prober) Option { return func(c *Checker) { c.prober = p } }

// WithMeasurer overrides the speed measurer.
func WithMeasurer(m Measurer) Option { return func(c *Checker) { c.measurer = m } }

// WithDialTimeout overrides the TCP-reachability dial timeout (the ceiling for
// the initial connect to the proxy host). Distinct from the proxied-request
// timeout so silent-drop hosts fail fast while slow-but-alive proxies still get
// a generous request window.
func WithDialTimeout(d time.Duration) Option { return func(c *Checker) { c.dialTimeout = d } }

// WithProbeTimeout overrides the connectivity-probe timeout (Step 2). Distinct
// from the overall request timeout so a reachable-but-slow node is declared
// alive quickly; the remainder of the budget is used for the speed measurement.
func WithProbeTimeout(d time.Duration) Option { return func(c *Checker) { c.probeTimeout = d } }

// WithSpeedtestFallbacks sets additional probe targets tried (in order) when the
// primary speedtest URL fails. A proxy is alive if it can reach ANY target.
func WithSpeedtestFallbacks(urls []string) Option {
	return func(c *Checker) { c.speedtestFallbacks = urls }
}

// WithEchoURLs sets the HTTP endpoints used to capture each alive node's EXIT
// IP for country attribution. They are tried in order after the liveness probe;
// the first that yields a parseable IP wins. The node host IP is only a fallback
// when none echo an IP.
func WithEchoURLs(urls []string) Option {
	return func(c *Checker) { c.echoURLs = urls }
}

// WithQualityEvaluator sets the offline IP-quality scorer run on each alive
// node's exit IP after liveness. nil (the default) disables quality scoring.
func WithQualityEvaluator(q QualityEvaluator) Option {
	return func(c *Checker) { c.quality = q }
}

// WithGeoResolver overrides the geo resolver.
func WithGeoResolver(r geo.Resolver) Option { return func(c *Checker) { c.geo = r } }

// WithHostResolver overrides the host -> IP resolver used for the GeoIP
// fallback when a check yields no egress IP.
func WithHostResolver(r HostResolver) Option { return func(c *Checker) { c.hostRes = r } }

const (
	// defaultCheckConcurrency is the worker pool size used when the caller passes
	// a non-positive concurrency to New.
	defaultCheckConcurrency = 10

	// defaultBatchSize is the progress-callback batch size used when the caller
	// does not pass one to CheckWithProgress.
	defaultBatchSize = 50

	// probeTimeoutNumerator / echoTimeoutNumerator / timeoutDenominator
	// apportion the per-node request deadline across phases: 3/5 to the
	// connectivity probe and 2/5 to the egress GET. The probe gets the larger
	// share so a reachable node is confirmed alive without waiting on a body
	// download; the egress GET gets the remainder so a slow echo endpoint can't
	// stall the worker. The speed measurement uses whatever is left after the
	// probe (see measureTimeout).
	probeTimeoutNumerator = 3
	echoTimeoutNumerator  = 2
	timeoutDenominator    = 5

	// minMeasureSecs is the floor for the measured elapsed time, avoiding a
	// divide-by-zero when the download completes in under a clock tick.
	minMeasureSecs = 0.001

	// bytesPerKiB converts a byte count into KiB for the SpeedKBps calculation.
	bytesPerKiB = 1024.0
)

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
	if c.prober == nil {
		c.prober = &realDoer{}
	}
	if c.measurer == nil {
		c.measurer = &realDoer{}
	}
	if c.hostRes == nil {
		c.hostRes = realHostResolver{}
	}
	if c.concurrency <= 0 {
		c.concurrency = defaultCheckConcurrency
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
	// The connectivity probe gets the larger share of the budget so a
	// reachable node is confirmed alive without waiting on a body download;
	// the remainder is reserved for the speed measurement on alive nodes.
	// WithProbeTimeout overrides this.
	if c.probeTimeout <= 0 {
		c.probeTimeout = c.timeout * probeTimeoutNumerator / timeoutDenominator
		if c.probeTimeout < time.Second {
			c.probeTimeout = time.Second
		}
	}
	// The egress GET is bounded to ~2/5 of the request budget — enough to fetch a
	// tiny echo body on a reachable node without stealing the whole per-node slot.
	if c.echoTimeout <= 0 {
		c.echoTimeout = c.timeout * echoTimeoutNumerator / timeoutDenominator
		if c.echoTimeout < time.Second {
			c.echoTimeout = time.Second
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
	batch := defaultBatchSize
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

// checkOne performs the full verification for a single proxy in five phases:
//
//  1. TCP reachability (short dial timeout) — silent-drop hosts fail fast.
//  2. Connectivity probe (probeTimeout) — a bodyless proxied request to a probe
//     target, looping primary + fallbacks; alive on the first target that
//     relays a response. This is the ONLY gate for Alive. ss/vmess/trojan go
//     through proxydial's real handshake here.
//  3. Speed measurement (remaining budget) — only for nodes already confirmed
//     alive in step 2, a bounded download gauges KBps. A measurement failure
//     (slow, short read, reset) leaves SpeedKBps at 0; it MUST NOT flip the
//     node back to dead, because reachability was already proven.
//  4. Country attribution — prefer the EXIT IP the proxy egresses with
//     (captured by tunnelling a GET to an echo endpoint through the node); fall
//     back to the node host IP only when no egress IP can be captured.
//  5. IP-quality scoring (offline only) — run on the same exit IP country was
//     attributed from, when a QualityEvaluator is configured; attaches a 0-100
//     score + type label (residential/datacenter/vpn/tor/proxy) + ASN/org.
//
// Anonymity is classified from the step-2 probe response headers.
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

	// Pick the doer pair for this scheme. HTTP/HTTPS/SOCKS5 use the standard
	// transport-backed prober/measurer; SOCKS4/ss/vmess/trojan go through
	// proxydial, which performs a REAL protocol handshake to the node — a port
	// that accepts TCP but speaks the wrong protocol fails the handshake and is
	// marked dead.
	prober, measurer := c.doersForScheme(p.Scheme)

	// Step 2: connectivity probe. Loop primary + fallbacks; alive on the first
	// target that relays a response. This is the sole gate for Alive.
	probeCtx, probeCancel := context.WithTimeout(ctx, c.probeTimeout)
	var (
		res        Result
		reachedIdx = -1
		lastErr    error
	)
	for i, target := range c.probeTargets() {
		r, err := prober.Probe(probeCtx, p, target, c.probeTimeout)
		if err == nil {
			res = r
			reachedIdx = i
			lastErr = nil
			break
		}
		lastErr = err
		if err == context.Canceled {
			break
		}
	}
	probeCancel()
	if lastErr != nil {
		// No target reachable → dead. Surface the last failure so the UI's
		// error-distribution diagnostics can categorize it (timeout / refused /
		// tls / dns / other) instead of marking the node dead with no reason.
		p.Alive = false
		if lastErr != context.Canceled {
			p.LatestError = lastErr.Error()
		}
		return p
	}

	// Step 3: speed measurement, only on the confirmed-reachable node, against
	// the SAME target that just succeeded (don't re-loop). Use the remainder of
	// the full timeout budget; a failure only means the speed is unknown.
	p.Alive = true
	p.LastSeen = now
	p.LatencyMs = res.LatencyMs
	p.Anonymity = classifyAnonymity(res.Headers)
	p.LatestError = ""
	if reachedIdx >= 0 {
		measureCtx, measureCancel := context.WithTimeout(ctx, c.measureTimeout())
		measureStart := time.Now()
		n, mErr := measurer.Measure(measureCtx, p, c.probeTargets()[reachedIdx], c.dlBytes, c.measureTimeout())
		measureElapsed := time.Since(measureStart)
		measureCancel()
		if mErr == nil && n > 0 {
			secs := measureElapsed.Seconds()
			if secs <= 0 {
				secs = minMeasureSecs
			}
			p.SpeedKBps = float64(n) / bytesPerKiB / secs
		}
		// mErr != nil → speed unknown, node stays alive. Don't overwrite
		// LatestError: the probe succeeded, so the node is healthy.
	}

	// Step 4: country attribution. Prefer the EXIT IP the proxy actually
	// egresses with (captured by tunnelling a GET to an echo endpoint through the
	// node) — that is the IP the wider internet sees and the one the GeoIP DB
	// must classify. Only when no egress IP can be captured (no echo endpoint
	// configured, or the node can't reach any) do we fall back to the node's host
	// IP: this misattributes relaying proxies (DE node egressing via US) but is
	// better than no country. echoCtx bounds the echo fetch.
	egressIP := res.EgressIP
	if egressIP == "" {
		echoCtx, echoCancel := context.WithTimeout(ctx, c.echoTimeout)
		egressIP = captureEgressIP(echoCtx, prober, p, c.echoURLs, c.echoTimeout)
		echoCancel()
	}
	// Persist the captured EXIT IP onto the node so the pool survives a restart
	// without re-probing every node and so same-IP rotation has data to work on.
	// This is ONLY set when echo succeeded (egressIP != "") — when echo failed
	// (no echoURLs configured, or the node couldn't reach any), egressIP is ""
	// and p.EgressIP stays empty, signalling "exit IP unknown"; attributeCountry
	// then falls back to the node's host IP for geo attribution only, and the
	// empty EgressIP is what callers (rotation, IP-quality re-score) see.
	p.EgressIP = egressIP
	c.attributeCountry(ctx, &p, egressIP)

	// Step 5: IP-quality scoring (offline only). Run only on the EXIT IP (the
	// same IP country was attributed from) and only when an evaluator is
	// configured. A dead node or an evaluator with no DBs loaded leaves the
	// zero value (Score 0, Type "") so the UI can show "not evaluated".
	if c.quality != nil && egressIP != "" {
		q := c.quality.Evaluate(ctx, egressIP)
		p.IPQualityScore = q.Score
		p.IPQualityType = q.Type
		p.ASN = q.ASN
		p.ASOrg = q.Org
	}
	return p
}

// doersForScheme returns the (prober, measurer) pair for the given scheme.
func (c *Checker) doersForScheme(scheme string) (Prober, Measurer) {
	if !supportsHTTPRequest(scheme) {
		pd := &proxyDialDoer{}
		return pd, pd
	}
	return c.prober, c.measurer
}

// measureTimeout is the budget reserved for the speed measurement: the full
// request timeout minus the probe timeout, with a small floor so a sliver of
// time is always available even when probeTimeout nearly equals timeout.
func (c *Checker) measureTimeout() time.Duration {
	d := c.timeout - c.probeTimeout
	if d < time.Second {
		d = time.Second
	}
	return d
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

// realDoer performs HTTP requests through the proxy. It is used in production;
// tests inject stub Probers/Measurers. It implements both interfaces so it can
// be wired via WithProber/WithMeasurer or the convenience WithDoer.
type realDoer struct{}

// Probe issues a GET through the proxy with NO body download — it only needs
// the response status + headers to confirm the proxy can relay a request and
// to read anonymity/egress-IP headers. The body is discarded immediately. This
// is the connectivity gate for Alive; a timeout here means the proxy could not
// reach the target, not that it is slow.
func (*realDoer) Probe(ctx context.Context, p model.Proxy, targetURL string, timeout time.Duration) (Result, error) {
	client := &http.Client{Timeout: timeout}
	client.Transport = proxyTransport(p)
	// Probe connections are one-shot (a different proxy per call), so keep-alive
	// only leaks idle sockets into TIME_WAIT. CloseIdleConnections on exit forces
	// immediate socket release instead of waiting on the GC finalizer — under
	// high concurrency (hundreds of nodes) the finalizer lag otherwise exhausts
	// the OS ephemeral port pool and later dials fail instantly (WSAENOBUFS),
	// which surfaces as "the back half of a check run all come back dead".
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return Result{}, err
	}
	// Don't ask the server for a body we're going to throw away.
	req.Header.Set("Accept", "text/html,*/*;q=0.8")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	// Drain + discard the body so the connection can be closed promptly rather
	// than lingering until the server gives up. io.Copy to io.Discard is enough
	// for a connectivity probe (the targets are tiny 204/trace responses); we do
	// NOT read downloadBytes here — that's Measure's job, run only on alive nodes.
	_, _ = io.Copy(io.Discard, resp.Body)
	latency := int(time.Since(start).Milliseconds())
	return Result{LatencyMs: latency, Headers: resp.Header, EgressIP: egressIPFromResponse(resp)}, nil
}

// Measure downloads downloadBytes through the proxy to gauge KBps. It is called
// ONLY on nodes already confirmed reachable by Probe, so an error here means the
// speed is unknown (SpeedKBps stays 0) — NOT that the node is dead. The caller
// interprets a non-nil error as "no speed", never as "dead".
func (*realDoer) Measure(ctx context.Context, p model.Proxy, targetURL string, downloadBytes int, timeout time.Duration) (int, error) {
	client := &http.Client{Timeout: timeout}
	client.Transport = proxyTransport(p)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	buf := make([]byte, downloadBytes)
	n, _ := io.ReadFull(resp.Body, buf)
	return n, nil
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
