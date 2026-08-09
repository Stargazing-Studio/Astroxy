package checker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// --- stubs ----------------------------------------------------------------

// stubDialer lets each test decide whether a given host:port is "reachable".
type stubDialer struct {
	fail  map[string]error // address → error; missing = success
	delay time.Duration
}

func (s *stubDialer) DialContext(_ context.Context, _ string, address string, _ time.Duration) (net.Conn, error) {
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	if err, ok := s.fail[address]; ok {
		return nil, err
	}
	return &pipeConn{}, nil
}

// pipeConn is a trivial in-memory net.Conn so Dial succeeds without a real socket.
type pipeConn struct{}

func (*pipeConn) Read(b []byte) (int, error)       { return 0, nil }
func (*pipeConn) Write(b []byte) (int, error)      { return len(b), nil }
func (*pipeConn) Close() error                     { return nil }
func (*pipeConn) LocalAddr() net.Addr              { return nil }
func (*pipeConn) RemoteAddr() net.Addr             { return nil }
func (*pipeConn) SetDeadline(time.Time) error      { return nil }
func (*pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (*pipeConn) SetWriteDeadline(time.Time) error { return nil }

// stubDoer is a fake Prober+Measurer. results/errs drive Probe; dlBytes drives
// Measure (bytes returned for a given host). It implements both interfaces so it
// can be wired via WithDoer.
type stubDoer struct {
	results  map[string]Result
	errs     map[string]error
	dlBytes  map[string]int // host → bytes Measure returns; defaults to 4096
	probes   int32
	measures int32
}

func (s *stubDoer) Probe(_ context.Context, p model.Proxy, _ string, _ time.Duration) (Result, error) {
	atomic.AddInt32(&s.probes, 1)
	if err, ok := s.errs[p.Host]; ok {
		return Result{}, err
	}
	if r, ok := s.results[p.Host]; ok {
		return r, nil
	}
	return Result{LatencyMs: 100, Headers: http.Header{}}, nil
}

func (s *stubDoer) Measure(_ context.Context, p model.Proxy, _ string, _ int, _ time.Duration) (int, error) {
	atomic.AddInt32(&s.measures, 1)
	if n, ok := s.dlBytes[p.Host]; ok {
		return n, nil
	}
	return 4096, nil
}

// stubGeo returns a fixed country for a fixed set of IPs.
type stubGeo struct {
	mu    sync.Mutex
	calls int32
}

func (s *stubGeo) Country(_ context.Context, ip string) (string, string, error) {
	atomic.AddInt32(&s.calls, 1)
	switch ip {
	case "203.0.113.1":
		return "US", "United States", nil
	case "198.51.100.1":
		return "JP", "Japan", nil
	default:
		return "", "", errors.New("no geo")
	}
}

func (s *stubGeo) callCount() int32 { return atomic.LoadInt32(&s.calls) }

// mkProxy returns a Proxy with the given fields.
func mkProxy(host string, port int, scheme string) model.Proxy {
	return model.Proxy{
		ID:     model.ProxyID(host, port, scheme),
		Host:   host,
		Port:   port,
		Scheme: scheme,
	}
}

// --- tests ----------------------------------------------------------------

// TestCheckAlive exercises a healthy HTTP proxy with elite anonymity and
// country attribution.
func TestCheckAlive(t *testing.T) {
	p := mkProxy("good.example", 8080, model.SchemeHTTP)
	c := New(2, 5, "http://speedtest", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{results: map[string]Result{
			"good.example": {LatencyMs: 50, Headers: http.Header{}, EgressIP: "203.0.113.1"},
		}, dlBytes: map[string]int{"good.example": 4096}}),
		WithGeoResolver(&stubGeo{}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive)
	assert.Equal(t, 50, out[0].LatencyMs)
	assert.Equal(t, model.AnonymityElite, out[0].Anonymity)
	assert.Equal(t, "US", out[0].Country)
	assert.Equal(t, "United States", out[0].CountryName)
	assert.Greater(t, out[0].SpeedKBps, 0.0)
}

// TestCheckDeadTCP verifies a proxy that fails the TCP dial is marked dead
// and that the Doer is never called.
func TestCheckDeadTCP(t *testing.T) {
	p := mkProxy("dead.example", 8080, model.SchemeHTTP)
	dialer := &stubDialer{fail: map[string]error{"dead.example:8080": errors.New("refused")}}
	doerCalls := int32(0)
	doer := &countingDoer{n: &doerCalls}
	c := New(2, 5, "http://speedtest", 1024, WithDialer(dialer), WithDoer(doer))
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.False(t, out[0].Alive)
	assert.Equal(t, int32(0), atomic.LoadInt32(&doerCalls))
}

// countingDoer records how many times Probe/Measure were invoked. It implements
// both Prober and Measurer so it can be wired via WithDoer.
type countingDoer struct {
	n *int32
}

func (c *countingDoer) Probe(_ context.Context, _ model.Proxy, _ string, _ time.Duration) (Result, error) {
	atomic.AddInt32(c.n, 1)
	return Result{LatencyMs: 10, Headers: http.Header{}}, nil
}

func (c *countingDoer) Measure(_ context.Context, _ model.Proxy, _ string, _ int, _ time.Duration) (int, error) {
	atomic.AddInt32(c.n, 1)
	return 1024, nil
}

// TestCheckAliveButMeasureFails verifies the core two-phase invariant: a node
// that is reachable (Probe succeeds) but whose speed measurement fails (Measure
// returns an error) must stay ALIVE with SpeedKBps 0. Previously reachability
// and download were one request, so a slow/short-read download flipped a
// reachable node to dead — the "代理存活率不对" symptom. Now Measure failure
// only means the speed is unknown.
func TestCheckAliveButMeasureFails(t *testing.T) {
	p := mkProxy("reach.example", 8080, model.SchemeHTTP)
	d := &probeOnlyDoer{latency: 120}
	c := New(2, 5, "http://speedtest", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(d),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive, "reachable node must stay alive even if Measure fails")
	assert.Equal(t, 120, out[0].LatencyMs)
	assert.Equal(t, 0.0, out[0].SpeedKBps, "speed unknown → 0, not dead")
	assert.Empty(t, out[0].LatestError, "probe succeeded; no error to surface")
	assert.Equal(t, int32(1), atomic.LoadInt32(&d.probes))
	assert.Equal(t, int32(1), atomic.LoadInt32(&d.measures))
}

// probeOnlyDoer succeeds Probe (reachable) but fails Measure (speed unknown).
type probeOnlyDoer struct {
	latency  int
	probes   int32
	measures int32
}

func (d *probeOnlyDoer) Probe(_ context.Context, _ model.Proxy, _ string, _ time.Duration) (Result, error) {
	atomic.AddInt32(&d.probes, 1)
	return Result{LatencyMs: d.latency, Headers: http.Header{}}, nil
}

func (d *probeOnlyDoer) Measure(_ context.Context, _ model.Proxy, _ string, _ int, _ time.Duration) (int, error) {
	atomic.AddInt32(&d.measures, 1)
	return 0, errors.New("measure: download reset")
}

// TestCheckDeadProxy verifies a TCP-reachable but proxy-unreachable host is
// marked dead.
func TestCheckDeadProxy(t *testing.T) {
	p := mkProxy("half.example", 8080, model.SchemeHTTP)
	c := New(2, 5, "http://speedtest", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{errs: map[string]error{"half.example": errors.New("timeout")}}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.False(t, out[0].Alive)
}

// TestCheckSlow verifies a slow proxy is alive with a high latency and the
// correct speed tier.
func TestCheckSlow(t *testing.T) {
	p := mkProxy("slow.example", 8080, model.SchemeHTTP)
	c := New(2, 5, "http://speedtest", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{results: map[string]Result{
			"slow.example": {LatencyMs: 2000, Headers: http.Header{}},
		}, dlBytes: map[string]int{"slow.example": 1024}}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive)
	assert.Equal(t, 2000, out[0].LatencyMs)
	assert.Equal(t, model.TierSlow, model.SpeedTier(out[0].LatencyMs))
}

// urlDoer fails every URL except those in ok, letting a test assert the
// multi-target fallback loop. It records the order URLs were attempted (via
// Probe — the fallback loop runs on Probe, not Measure). Measure returns a
// fixed 512 bytes so alive nodes get a non-zero speed.
type urlDoer struct {
	ok      []string
	attempt []string
}

func (u *urlDoer) Probe(_ context.Context, _ model.Proxy, url string, _ time.Duration) (Result, error) {
	u.attempt = append(u.attempt, url)
	for _, a := range u.ok {
		if a == url {
			return Result{LatencyMs: 80, Headers: http.Header{}, EgressIP: "203.0.113.9"}, nil
		}
	}
	return Result{}, errors.New("proxy: target unreachable")
}

func (u *urlDoer) Measure(_ context.Context, _ model.Proxy, _ string, _ int, _ time.Duration) (int, error) {
	return 512, nil
}

// TestCheckFallbackRecovers verifies that a proxy which fails the primary
// probe target but reaches a fallback is marked alive — the core fix for the
// low survival rate (single-target probing was falsely killing ~11% of nodes).
func TestCheckFallbackRecovers(t *testing.T) {
	primary := "http://primary.example/generate_204"
	fallback := "http://fallback.example/generate_204"
	p := mkProxy("rec.example", 8080, model.SchemeHTTP)
	d := &urlDoer{ok: []string{fallback}}
	c := New(2, 5, primary, 1024,
		WithDialer(&stubDialer{}),
		WithDoer(d),
		WithSpeedtestFallbacks([]string{fallback}),
		WithGeoResolver(&stubGeo{}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive)
	assert.Equal(t, 80, out[0].LatencyMs)
	// Primary must be tried first, then the fallback that succeeds.
	require.Len(t, d.attempt, 2)
	assert.Equal(t, primary, d.attempt[0])
	assert.Equal(t, fallback, d.attempt[1])
}

// TestCheckAllTargetsFail verifies a proxy reaching no target is dead and the
// last failure's error is surfaced for the UI's error distribution.
func TestCheckAllTargetsFail(t *testing.T) {
	primary := "http://primary.example/generate_204"
	p := mkProxy("noreach.example", 8080, model.SchemeHTTP)
	d := &urlDoer{ok: nil}
	c := New(2, 5, primary, 1024,
		WithDialer(&stubDialer{}),
		WithDoer(d),
		WithSpeedtestFallbacks([]string{"http://fb1.example/", "http://fb2.example/"}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.False(t, out[0].Alive)
	assert.NotEmpty(t, out[0].LatestError)
	// All three targets attempted in order.
	require.Len(t, d.attempt, 3)
}

// TestCheckWithProgress verifies the progress callback is invoked once per batch
// and that the union of batches equals the full result set — the property the
// scheduler relies on to persist + publish incrementally.
func TestCheckWithProgress(t *testing.T) {
	const n = 25
	ps := make([]model.Proxy, n)
	for i := 0; i < n; i++ {
		ps[i] = mkProxy(fmt.Sprintf("h%d.example", i), 8080, model.SchemeHTTP)
	}
	c := New(8, 5, "http://speedtest", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{results: map[string]Result{
			"ok.example": {LatencyMs: 10, Headers: http.Header{}},
		}}),
	)
	var batches [][]model.Proxy
	out := c.CheckWithProgress(context.Background(), ps, func(batch []model.Proxy) error {
		dup := make([]model.Proxy, len(batch))
		copy(dup, batch)
		batches = append(batches, dup)
		return nil
	}, 10)

	require.Len(t, out, n)
	// Batches are at most batchSize; a final remainder batch carries the tail.
	totalSeen := 0
	seen := make(map[string]bool)
	for _, b := range batches {
		assert.LessOrEqual(t, len(b), 10)
		for _, p := range b {
			assert.False(t, seen[p.ID], "node reported twice")
			seen[p.ID] = true
			totalSeen++
		}
	}
	assert.Equal(t, n, totalSeen, "every node surfaced through progress")
}

// TestCheckWithProgressAbort verifies a progress error aborts the run early.
func TestCheckWithProgressAbort(t *testing.T) {
	const n = 50
	ps := make([]model.Proxy, n)
	for i := 0; i < n; i++ {
		ps[i] = mkProxy(fmt.Sprintf("a%d.example", i), 8080, model.SchemeHTTP)
	}
	c := New(4, 5, "http://speedtest", 1024,
		WithDialer(&stubDialer{delay: 5 * time.Millisecond}),
		WithDoer(&stubDoer{results: map[string]Result{
			"ok.example": {LatencyMs: 10, Headers: http.Header{}},
		}}),
	)
	calls := 0
	out := c.CheckWithProgress(context.Background(), ps, func(batch []model.Proxy) error {
		calls++
		return errors.New("stop")
	}, 10)
	// Aborted after the first batch; fewer than n results observed.
	assert.Less(t, len(out), n)
	assert.Equal(t, 1, calls, "aborted on first batch error")
}

// TestAnonymity runs the three anonymity classification cases.
func TestAnonymity(t *testing.T) {
	cases := []struct {
		name string
		h    http.Header
		want string
	}{
		{"transparent", http.Header{"X-Forwarded-For": {"1.2.3.4"}}, model.AnonymityTransparent},
		{"anonymous", http.Header{"Via": {"1.1 proxy"}}, model.AnonymityAnonymous},
		{"elite", http.Header{}, model.AnonymityElite},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mkProxy("anon.example", 8080, model.SchemeHTTP)
			ck := New(1, 5, "http://x", 1024,
				WithDialer(&stubDialer{}),
				WithDoer(&stubDoer{results: map[string]Result{
					"anon.example": {LatencyMs: 50, Headers: tc.h},
				}}),
			)
			out := ck.Check(context.Background(), []model.Proxy{p})[0]
			assert.Equal(t, tc.want, out.Anonymity)
		})
	}
}

// TestCountryAttach verifies the geo resolver is invoked with the egress IP and
// the result is attached to the proxy.
func TestCountryAttach(t *testing.T) {
	p := mkProxy("geo.example", 8080, model.SchemeHTTP)
	g := &stubGeo{}
	c := New(1, 5, "http://x", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{results: map[string]Result{
			"geo.example": {LatencyMs: 50, Headers: http.Header{}, EgressIP: "198.51.100.1"},
		}}),
		WithGeoResolver(g),
	)
	out := c.Check(context.Background(), []model.Proxy{p})[0]
	assert.Equal(t, "JP", out.Country)
	assert.Equal(t, "Japan", out.CountryName)
	assert.Equal(t, int32(1), g.callCount())
}

// TestCountryFallbackOnHostIP verifies that when the Doer returns no egress
// IP, the checker falls back to resolving the node's host and attributing the
// country from that IP. This is the B2 host-IP fallback for ss/vmess/trojan
// nodes (and for transparent proxies that hide the client IP).
func TestCountryFallbackOnHostIP(t *testing.T) {
	p := mkProxy("noeg.example", 8080, model.SchemeHTTP)
	g := &stubGeo{}
	hr := &stubHostResolver{ip: "203.0.113.1"}
	c := New(1, 5, "http://x", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{results: map[string]Result{
			"noeg.example": {LatencyMs: 50, Headers: http.Header{}},
		}}),
		WithGeoResolver(g),
		WithHostResolver(hr),
	)
	out := c.Check(context.Background(), []model.Proxy{p})[0]
	assert.Equal(t, "US", out.Country)
	assert.Equal(t, "United States", out.CountryName)
	assert.Equal(t, int32(1), g.callCount())
	assert.Equal(t, int32(1), hr.calls())
}

// TestCountrySkippedWhenNoEgressAndNoResolver verifies the geo resolver is not
// called when there is no egress IP and no host resolver to derive one. This
// preserves the graceful-degradation behavior for HTTP proxies when DNS is
// unavailable.
func TestCountrySkippedWhenNoEgressAndNoResolver(t *testing.T) {
	p := mkProxy("noeg.example", 8080, model.SchemeHTTP)
	g := &stubGeo{}
	c := New(1, 5, "http://x", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{results: map[string]Result{
			"noeg.example": {LatencyMs: 50, Headers: http.Header{}},
		}}),
		WithGeoResolver(g),
		WithHostResolver(&stubHostResolver{err: errors.New("no dns")}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})[0]
	assert.Equal(t, "", out.Country)
	assert.Equal(t, int32(0), g.callCount())
}

// stubHostResolver returns a fixed IP (or error) for every host, letting the
// host-IP fallback path be exercised deterministically without DNS.
type stubHostResolver struct {
	ip    string
	err   error
	count int32
}

func (s *stubHostResolver) LookupIP(_ context.Context, _ string) (string, error) {
	atomic.AddInt32(&s.count, 1)
	if s.err != nil {
		return "", s.err
	}
	return s.ip, nil
}

func (s *stubHostResolver) calls() int32 { return atomic.LoadInt32(&s.count) }

// TestConcurrency checks that many proxies are processed with bounded
// concurrency and all complete.
func TestConcurrency(t *testing.T) {
	const n = 50
	var ps []model.Proxy
	for i := 0; i < n; i++ {
		ps = append(ps, mkProxy("h"+itoaT(i), 8080, model.SchemeHTTP))
	}
	c := New(8, 5, "http://x", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&stubDoer{}),
	)
	out := c.Check(context.Background(), ps)
	assert.Len(t, out, n)
	for _, p := range out {
		assert.True(t, p.Alive)
	}
}

// itoaT is a small int->string helper for the test.
func itoaT(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// TestNonHTTPSchemeUsesProxyDial verifies ss/vmess/trojan go through the
// proxydial handshake path (not the HTTP Doer). Without a real ss server the
// handshake fails and the node is correctly marked NOT alive — the old
// TCP-dial-only false-alive path is gone.
func TestNonHTTPSchemeUsesProxyDial(t *testing.T) {
	calls := int32(0)
	doer := &countingDoer{n: &calls}
	c := New(1, 2, "http://x", 1024,
		// Step-1 TCP reachability uses the stub (succeeds). Step-2 proxydial
		// dials for real; 127.0.0.1:1 is closed so the handshake fails fast.
		WithDialer(&stubDialer{}),
		WithDoer(doer),
	)
	p := mkProxy("127.0.0.1", 1, model.SchemeSS)
	p.Password = "test-password"
	out := c.Check(context.Background(), []model.Proxy{p})[0]
	// Handshake fails (no ss server on 127.0.0.1:1) → not alive.
	assert.False(t, out.Alive)
	// The HTTP doer must never be invoked for non-HTTP schemes.
	assert.Equal(t, int32(0), atomic.LoadInt32(&calls))
	// LatestError should carry the handshake failure reason.
	assert.NotEmpty(t, out.LatestError)
}

// TestEmptyInput ensures Check handles an empty slice without blocking.
func TestEmptyInput(t *testing.T) {
	c := New(4, 5, "http://x", 1024)
	out := c.Check(context.Background(), nil)
	assert.Empty(t, out)
}

// TestClassifyAnonymityDirect covers the header classifier directly.
func TestClassifyAnonymityDirect(t *testing.T) {
	assert.Equal(t, model.AnonymityTransparent, classifyAnonymity(http.Header{"X-Forwarded-For": {"1"}}))
	assert.Equal(t, model.AnonymityAnonymous, classifyAnonymity(http.Header{"Via": {"x"}}))
	assert.Equal(t, model.AnonymityAnonymous, classifyAnonymity(http.Header{"X-Proxies": {"x"}}))
	assert.Equal(t, model.AnonymityElite, classifyAnonymity(http.Header{}))
}

// TestGeoStubResolver just confirms the stub geo interface satisfies geo.Resolver.
func TestGeoStubResolver(t *testing.T) {
	var _ geo.Resolver = (*stubGeo)(nil)
}
