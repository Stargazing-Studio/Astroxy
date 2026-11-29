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
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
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
	LatencyMs  int
	StatusCode int
	Headers    http.Header
	EgressIP   string // the IP the probe target saw (used for geo)
}

// Checker orchestrates a worker pool that checks proxies.
type Checker struct {
	engine         proxydial.OutboundEngine
	scenarios      []model.ScenarioTemplate
	scenarioPolicy *netguard.Policy
	verifyProxyTLS bool
	targets        []model.ProbeTarget
	endpointPolicy *netguard.Policy
	slots          chan struct{}
	dialer         Dialer
	prober         Prober
	measurer       Measurer
	geo            geo.Resolver
	hostRes        HostResolver
	concurrency    int
	timeout        time.Duration
	dialTimeout    time.Duration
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
	// quality scores the exit IP (after liveness) against offline IP-quality
	// databases (ASN + VPN CIDR + Tor). nil = skip quality scoring.
	quality QualityEvaluator

	// timeoutMu guards ts, the immutable per-run timeout budget. New populates it
	// once at construction; SetTimeoutS swaps a fresh budget in at runtime
	// (config hot-reload). Each Check snapshots it once so an in-flight run never
	// races a concurrent reload.
	timeoutMu sync.RWMutex
	ts        timeoutSet
}

// timeoutSet is the immutable timeout budget a Check run reads. Separating the
// derived sub-timeouts (dial/probe/echo) from the raw request timeout lets a
// runtime change swap the whole set atomically under timeoutMu.
type timeoutSet struct {
	request time.Duration
	dial    time.Duration
	probe   time.Duration
	echo    time.Duration
}

// measure is the budget reserved for the speed measurement: the full request
// timeout minus the probe timeout, with a one-second floor so a sliver is always
// available even when probe nearly equals request.
func (ts timeoutSet) measure() time.Duration {
	d := ts.request - ts.probe
	if d < time.Second {
		d = time.Second
	}
	return d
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

func WithTLSVerification(required bool) Option {
	return func(c *Checker) { c.verifyProxyTLS = required }
}

func WithEngine(engine proxydial.OutboundEngine) Option {
	return func(c *Checker) { c.engine = engine }
}
func (c *Checker) Probeable(p model.Proxy) bool {
	return proxydial.Probeable(p) || proxydial.SupportedBy(c.engine, p)
}

func WithEndpointPolicy(p *netguard.Policy) Option {
	return func(c *Checker) { c.endpointPolicy = p }
}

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
	// probe (see timeoutSet.measure).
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
	c.slots = make(chan struct{}, c.concurrency)
	// Seed the atomic timeout budget. Explicit per-field overrides
	// (WithDialTimeout / WithProbeTimeout) win over the derived values;
	// production wiring sets none of them.
	c.ts = deriveTimeouts(c.timeout)
	if c.dialTimeout > 0 {
		c.ts.dial = c.dialTimeout
	}
	if c.probeTimeout > 0 {
		c.ts.probe = c.probeTimeout
	}
	return c
}

// deriveTimeouts computes the per-request, dial, probe, and echo budgets from
// the raw request timeout, mirroring the construction-time derivation.
//
// The TCP-reachability dial gets its own (shorter) ceiling: most dead free
// proxies silently drop SYN packets and only fail on the full request timeout,
// which at 8s caps throughput at concurrency/8 nodes/sec — far too slow to
// check ~15k nodes in a reasonable window. A 3s dial ceiling lets silent hosts
// fail fast while the proxied-request timeout stays generous for slow but alive
// proxies. The connectivity probe gets the larger share of the budget so a
// reachable node is confirmed alive without waiting on a body download; the
// remainder is reserved for the speed measurement. The egress GET is bounded to
// ~2/5 of the request budget.
func deriveTimeouts(request time.Duration) timeoutSet {
	const dialCeiling = 3 * time.Second
	ts := timeoutSet{request: request}
	ts.dial = request
	if ts.dial > dialCeiling {
		ts.dial = dialCeiling
	}
	ts.probe = request * probeTimeoutNumerator / timeoutDenominator
	if ts.probe < time.Second {
		ts.probe = time.Second
	}
	ts.echo = request * echoTimeoutNumerator / timeoutDenominator
	if ts.echo < time.Second {
		ts.echo = time.Second
	}
	return ts
}

// SetTimeoutS updates the per-request timeout (seconds) at runtime and
// re-derives the dial/probe/echo sub-timeouts from it. This is the config
// hot-reload path (PUT /api/config health_check_timeout); a non-positive value
// is ignored so a zero field cannot disable the checker's timeouts. Explicit
// WithDialTimeout / WithProbeTimeout overrides are not preserved. Safe to call
// concurrently with an in-flight Check: the new budget lands in ts under
// timeoutMu and the next Check snapshots it.
func (c *Checker) SetTimeoutS(seconds int) {
	if seconds <= 0 {
		return
	}
	c.timeoutMu.Lock()
	c.ts = deriveTimeouts(time.Duration(seconds) * time.Second)
	c.timeoutMu.Unlock()
}

// timeoutSnapshot returns the current timeout budget under the read lock.
func (c *Checker) timeoutSnapshot() timeoutSet {
	c.timeoutMu.RLock()
	defer c.timeoutMu.RUnlock()
	return c.ts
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
// nil this behaves exactly like Check. Results flush every 250 ms or at the
// requested batch size, whichever comes first.
func (c *Checker) CheckWithProgress(ctx context.Context, ps []model.Proxy, progress Progress, batchSize ...int) []model.Proxy {
	c.timeoutMu.RLock()
	plans := append([]model.ScenarioTemplate(nil), c.scenarios...)
	c.timeoutMu.RUnlock()
	runner := newScenarioRunner(ctx, plans, c.scenarioPolicy)
	defer runner.close()
	ctx = context.WithValue(ctx, scenarioRunnerKey{}, runner)
	ctx = proxydial.WithTLSVerification(ctx, c.verifyProxyTLS)
	if c.engine != nil {
		ctx = proxydial.WithEngine(ctx, c.engine)
	}
	ctx = context.WithValue(ctx, targetsKey{}, c.targetSnapshot())
	if c.endpointPolicy != nil {
		ctx = netguard.WithPolicy(ctx, c.endpointPolicy)
	}
	if planner, ok := c.engine.(interface {
		CheckGroups([]model.Proxy) [][]model.Proxy
		PrepareChecks(context.Context, []model.Proxy) (context.Context, []model.Proxy, func())
	}); ok {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		var callback Progress
		if progress != nil {
			callback = func(nodes []model.Proxy) error {
				err := progress(nodes)
				if err != nil {
					cancel()
				}
				return err
			}
		}
		out := make([]model.Proxy, 0, len(ps))
		for _, group := range planner.CheckGroups(ps) {
			for len(group) > 0 && ctx.Err() == nil {
				batchCtx, ready, release := planner.PrepareChecks(ctx, group)
				out = append(out, c.checkBatchWithProgress(batchCtx, ready, callback, batchSize...)...)
				release()
				if len(ready) == 0 {
					break
				}
				done := make(map[string]bool, len(ready))
				for _, p := range ready {
					done[model.ConfigHashOf(p)] = true
				}
				remaining := make([]model.Proxy, 0, len(group)-len(ready))
				for _, p := range group {
					if !done[model.ConfigHashOf(p)] {
						remaining = append(remaining, p)
					}
				}
				group = remaining
			}
		}
		return out
	}
	return c.checkBatchWithProgress(ctx, ps, progress, batchSize...)
}

func (c *Checker) checkBatchWithProgress(ctx context.Context, ps []model.Proxy, progress Progress, batchSize ...int) []model.Proxy {
	if len(ps) == 0 {
		return ps
	}
	ctx, cancel := context.WithCancel(ctx)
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

	var results chan model.Proxy
	if progress != nil {
		results = make(chan model.Proxy, min(len(ps), 4*conc))
	}
	checked := make([]model.Proxy, len(ps))
	var completed atomic.Int64
	ts := c.timeoutSnapshot()
	var next atomic.Int64
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				idx := int(next.Add(1) - 1)
				if idx >= len(ps) {
					return
				}
				select {
				case c.slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				p := ps[idx]
				r := func() (r model.Proxy) {
					defer func() { <-c.slots }()
					defer func() {
						if v := recover(); v != nil {
							r = p
							r.Alive = false
							r.LastCheck = time.Now()
							r.LatestError = fmt.Sprintf("probe panic: %v", v)
						}
					}()
					return c.checkOne(ctx, p, ts)
				}()
				if ctx.Err() != nil {
					return
				}
				if progress == nil {
					checked[int(completed.Add(1)-1)] = r
					continue
				}
				select {
				case results <- r:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	if progress == nil {
		wg.Wait()
		return checked[:int(completed.Load())]
	}
	go func() { wg.Wait(); close(results) }()

	out := checked[:0]
	batchBuf := make([]model.Proxy, 0, min(batch, len(ps)))
	flush := func() error {
		if len(batchBuf) == 0 {
			return nil
		}
		err := progress(batchBuf)
		batchBuf = batchBuf[:0]
		return err
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case r, ok := <-results:
			if !ok {
				_ = flush()
				return out
			}
			out = append(out, r)
			batchBuf = append(batchBuf, r)
			if len(batchBuf) >= batch {
				if err := flush(); err != nil {
					return out
				}
			}
		case <-ticker.C:
			if err := flush(); err != nil {
				return out
			}
		}
	}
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
// Request anonymity remains unknown without an explicit echo measurement.
func (c *Checker) checkOne(ctx context.Context, p model.Proxy, ts timeoutSet) model.Proxy {
	p.CheckSkipped = ""
	original := p
	now := time.Now()
	observation := &model.ProbeObservation{CheckedAt: now, Steps: []model.ProbeStep{}}
	skip := func(reason string) model.Proxy {
		original.CheckSkipped = reason
		observation.Skipped = reason
		original.Observation = observation
		return original
	}
	p.Observation = observation
	defer func() {
		observation.DurationMS = time.Since(now).Milliseconds()
		for i := range observation.Steps {
			if len(observation.Steps[i].Error) > 1024 {
				observation.Steps[i].Error = observation.Steps[i].Error[:1024]
			}
		}
	}()
	targets := c.probeTargets()
	if configured, _ := ctx.Value(targetsKey{}).([]model.ProbeTarget); len(configured) > 0 {
		targets = make([]string, len(configured))
		for i, target := range configured {
			targets[i] = target.URL
		}
	}
	observation.Steps = append(observation.Steps, model.ProbeStep{Stage: "tcp", State: "not_tested", TimeoutMS: ts.dial.Milliseconds()})
	for _, target := range targets {
		observation.Steps = append(observation.Steps, model.ProbeStep{Stage: "target", Target: target, State: "not_tested", TimeoutMS: ts.probe.Milliseconds()})
	}
	p.LastCheck = now
	if !c.Probeable(p) {
		observation.Steps[0].State = "skipped"
		observation.Steps[0].Error = "local checker does not support this protocol or transport"
		return skip(proxydial.ProbeSupport(p).Reason)
	}
	p.HealthExpiresAt = now.Add(model.HealthMaxAge)
	p.Alive = false
	p.Anonymity = model.AnonymityUnknown
	p.AnonymityEvidence = ""
	p.AnonymityValidUntil = time.Time{}
	p.Scenarios = nil

	// Step 1: TCP reachability, for TCP-based protocols only. Use the
	// (shorter) dial timeout so silent-drop hosts fail fast instead of burning
	// the full request timeout per node.
	//
	// QUIC-based protocols (hysteria2/tuic) listen on UDP and may expose NO TCP
	// listener at all: a refused TCP dial says nothing about a live QUIC
	// service. Gating them on TCP reachability killed every UDP-only node before
	// its protocol handshake could run. They skip this precheck and rely on the
	// step-2 handshake — the proxyDialDoer actually speaks QUIC to the node, so
	// a dead node still fails (there is no TCP-dial false-alive here).
	if ctx.Err() != nil {
		return p
	}
	p.SpeedKBps = 0
	if !isQUICScheme(p.Scheme) && !proxydial.UsesEngine(ctx, p) {
		started := time.Now()
		conn, err := c.dialer.DialContext(ctx, "tcp", addr(p), ts.dial)
		observation.Steps[0].DurationMS = time.Since(started).Milliseconds()
		observation.Steps[0].State = "success"
		if err != nil {
			observation.Steps[0].State = "failed"
			observation.Steps[0].Error = err.Error()
		}
		if err != nil {
			p.Alive = false
			if errors.Is(err, netguard.ErrDNSUnavailable) {
				observation.Steps[0].State = "skipped"
				return skip("dns_unavailable")
			}
			if errors.Is(err, netguard.ErrDenied) {
				observation.Steps[0].State = "skipped"
				return skip("policy_blocked")
			}
			if err != context.Canceled {
				p.LatestError = err.Error()
			}
			return p
		}
		if conn != nil {
			_ = conn.Close()
		}
	} else {
		observation.Steps[0].State = "not_applicable"
	}

	// Pick the doer pair for this scheme. HTTP/HTTPS/SOCKS5 use the standard
	// transport-backed prober/measurer; SOCKS4/ss/vmess/trojan go through
	// proxydial, which performs a REAL protocol handshake to the node — a port
	// that accepts TCP but speaks the wrong protocol fails the handshake and is
	// marked dead.
	prober, measurer := c.doersForScheme(p.Scheme)

	// Step 2: connectivity probe. Loop primary + fallbacks; alive on the first
	// target that relays a response. This is the sole gate for Alive.
	var res Result
	reachedIdx := -1
	var lastErr error
	for i, target := range targets {
		if ctx.Err() != nil {
			p.LatestError = ctx.Err().Error()
			return p
		}
		attempt, cancel := context.WithTimeout(ctx, ts.probe)
		started := time.Now()
		r, err := prober.Probe(attempt, p, target, ts.probe)
		cancel()
		step := &observation.Steps[i+1]
		step.DurationMS = time.Since(started).Milliseconds()
		step.State = "success"
		if err != nil {
			step.State = "failed"
			step.Error = err.Error()
			if errors.Is(err, netguard.ErrDNSUnavailable) {
				step.State = "skipped"
				return skip("dns_unavailable")
			}
			if errors.Is(err, proxydial.ErrEngineUnavailable) {
				step.State = "skipped"
				return skip("engine_unavailable")
			}
			if errors.Is(err, proxydial.ErrInsecureTLS) {
				step.State = "skipped"
				return skip("tls_policy_blocked")
			}
			if errors.Is(err, netguard.ErrDenied) || errors.Is(err, proxydial.ErrUnsupported) {
				step.State = "skipped"
				if errors.Is(err, netguard.ErrDenied) {
					return skip("policy_blocked")
				}
				return skip("unsupported_protocol")
			}
		}
		if err == nil {
			res = r
			reachedIdx = i
			lastErr = nil
			break
		}
		lastErr = err
		if ctx.Err() != nil || errors.Is(err, proxydial.ErrUnsupported) {
			break
		}
	}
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
	p.AnonymityEvidence = ""
	p.LatestError = ""
	if reachedIdx >= 0 && res.StatusCode != http.StatusNoContent {
		measureCtx, measureCancel := context.WithTimeout(ctx, ts.measure())
		measureStart := time.Now()
		n, mErr := measurer.Measure(measureCtx, p, targets[reachedIdx], c.dlBytes, ts.measure())
		measureElapsed := time.Since(measureStart)
		measureCancel()
		step := model.ProbeStep{Stage: "speed", State: "success", DurationMS: measureElapsed.Milliseconds(), TimeoutMS: ts.measure().Milliseconds()}
		if mErr != nil {
			step.State = "failed"
			step.Error = mErr.Error()
		}
		observation.Steps = append(observation.Steps, step)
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
	// better than no country. Each echo attempt has its own timeout.
	echoStarted := time.Now()
	egressIP := res.EgressIP
	if egressIP == "" {
		egressIP = captureEgressIP(ctx, prober, p, c.echoURLs, ts.echo)
	}
	echoState := "success"
	if egressIP == "" {
		echoState = "no_data"
		if len(c.echoURLs) == 0 {
			echoState = "not_configured"
		}
	}
	observation.Steps = append(observation.Steps, model.ProbeStep{Stage: "exit_ip", State: echoState, DurationMS: time.Since(echoStarted).Milliseconds(), TimeoutMS: ts.echo.Milliseconds()})
	// Persist the captured EXIT IP onto the node so the pool survives a restart
	// without re-probing every node and so same-IP rotation has data to work on.
	// This is ONLY set when echo succeeded (egressIP != "") — when echo failed
	// (no echoURLs configured, or the node couldn't reach any), egressIP is ""
	// and p.EgressIP stays empty, signalling "exit IP unknown"; attributeCountry
	// then falls back to the node's host IP for geo attribution only, and the
	// empty EgressIP is what callers (rotation, IP-quality re-score) see.
	if p.EgressIP != egressIP {
		p.IPQualityScore, p.IPQualityType, p.ASN, p.ASOrg = 0, "", 0, ""
	}
	p.EgressIP = egressIP
	if c.geo != nil {
		geoStarted := time.Now()
		geoCtx, geoCancel := context.WithTimeout(ctx, ts.echo)
		c.attributeCountry(geoCtx, &p, egressIP)
		geoCancel()
		observation.Steps = append(observation.Steps, model.ProbeStep{Stage: "geo", State: "completed", DurationMS: time.Since(geoStarted).Milliseconds(), TimeoutMS: ts.echo.Milliseconds()})
	}

	// Quality uses the observed exit; the proxy host is only a GeoIP fallback.
	c.ScoreQuality(ctx, &p)
	if runner, ok := ctx.Value(scenarioRunnerKey{}).(*scenarioRunner); ok {
		runner.check(ctx, &p)
	}
	return p
}

// ScoreQuality updates metadata for the observed exit without probing the proxy.
func (c *Checker) ScoreQuality(ctx context.Context, p *model.Proxy) {
	p.IPQualityScore, p.IPQualityType, p.ASN, p.ASOrg = 0, "", 0, ""
	p.IPQualityStatus = "no_exit_ip"
	if p.EgressIP == "" {
		return
	}
	p.IPQualityStatus = "database_unavailable"
	if c.quality == nil {
		return
	}
	if ready, ok := c.quality.(interface{ Enabled() bool }); ok && !ready.Enabled() {
		return
	}
	q := c.quality.Evaluate(ctx, p.EgressIP)
	p.IPQualityScore, p.IPQualityType, p.ASN, p.ASOrg = q.Score, q.Type, q.ASN, q.Org
	p.IPQualityStatus = "evaluated"
	if q.Type == "" || q.Type == "unknown" {
		p.IPQualityStatus = "unknown"
	}
}

// doersForScheme returns the (prober, measurer) pair for the given scheme.
func (c *Checker) doersForScheme(scheme string) (Prober, Measurer) { return c.prober, c.measurer }

// isQUICScheme reports whether scheme is a QUIC-based (UDP) proxy protocol. A
// QUIC node may have no TCP listener at all, so the TCP-reachability precheck
// must not gate it and the prober must speak QUIC itself (proxydial).
func isQUICScheme(scheme string) bool {
	switch scheme {
	case model.SchemeHysteria2, model.SchemeTUIC:
		return true
	default:
		return false
	}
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
		p.Region = geo.RegionOf(code)
	}
}

// addr formats host:port for the dialer.
func addr(p model.Proxy) string {
	return net.JoinHostPort(p.Host, fmt.Sprint(p.Port))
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

// Response headers cannot prove which request headers reached the origin.
func classifyAnonymity(h http.Header) string {
	return model.AnonymityUnknown
}

// --- Default (real) implementations ----------------------------------------

// Only a successful target response proves relay connectivity.
func probeStatusError(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusProxyAuthRequired:
		return fmt.Errorf("probe: proxy authentication required (%d)", resp.StatusCode)
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return fmt.Errorf("probe: upstream gateway error (%d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("probe: target returned status %d", resp.StatusCode)
	}
	return nil
}

// realDialer uses net.Dialer.
type realDialer struct{}

// DialContext dials the address with the supplied timeout.
func (realDialer) DialContext(ctx context.Context, network, address string, timeout time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout}
	return netguard.Dial(ctx, network, address, d.DialContext)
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
func (*realDoer) Probe(ctx context.Context, p model.Proxy, target string, timeout time.Duration) (Result, error) {
	return (&proxyDialDoer{}).Probe(ctx, p, target, timeout)
}

func (*realDoer) Measure(ctx context.Context, p model.Proxy, target string, size int, timeout time.Duration) (int, error) {
	return (&proxyDialDoer{}).Measure(ctx, p, target, size, timeout)
}

func proxyTransport(p model.Proxy) http.RoundTripper {
	return (&proxyDialDoer{}).client(p, 0).Transport
}
func proxyURL(p model.Proxy) *urlURL { return buildProxyURL(p) }
