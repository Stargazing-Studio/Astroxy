package checker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestParseEgressIP covers each echo-endpoint body format the parser must
// handle: Cloudflare trace (ip= line), bare-IP bodies, and JSON {ip}/{origin}.
func TestParseEgressIP(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"trace", "fl=h\nh=1.1.1.1\nip=203.0.113.5\nts=1\nvisit_scheme=http\nuag=astroxy\n", "203.0.113.5"},
		{"bare_ipv4", "203.0.113.5\n", "203.0.113.5"},
		{"bare_ipv6", "2001:db8::1\n", "2001:db8::1"},
		{"ipify", "203.0.113.9", "203.0.113.9"},
		{"json_ip", `{"ip":"198.51.100.7"}`, "198.51.100.7"},
		{"json_origin", `{"origin":"203.0.113.8"}`, "203.0.113.8"},
		{"garbage", "no ip here at all", ""},
		{"empty", "", ""},
		{"trace_garbled_ip", "ip=not-an-ip\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, parseEgressIP([]byte(tc.body)))
		})
	}
}

func TestRealDoerEgressFromEchoServer(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		conn, reader, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = fmt.Fprint(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		req, err := http.ReadRequest(reader.Reader)
		if err != nil {
			return
		}
		defer req.Body.Close()
		assert.Equal(t, http.MethodGet, req.Method)
		assert.Equal(t, "echo.invalid", req.Host)
		body := "ip=203.0.113.42\n"
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	}))
	defer proxy.Close()
	host, port := hostPortOf(proxy.URL)
	p := model.Proxy{Host: host, Port: port, Scheme: model.SchemeHTTP}
	ip, err := (&realDoer{}).Egress(context.Background(), p, "http://echo.invalid/", 2*time.Second)
	require.NoError(t, err)
	assert.Equal(t, "203.0.113.42", ip)
}

// TestCaptureEgressIPEmptyWhenNoEchoURLs confirms the helper returns "" with no
// configured endpoints (the host-IP fallback path in attributeCountry).
func TestCaptureEgressIPEmptyWhenNoEchoURLs(t *testing.T) {
	p := mkProxy("h", 80, model.SchemeHTTP)
	got := captureEgressIP(context.Background(), &realDoer{}, p, nil, time.Second)
	assert.Equal(t, "", got)
}

// TestCaptureEgressIPFallbacksThroughEndpoints builds a stub prober that fails
// the first echo URL and succeeds on the second, asserting captureEgressIP
// returns the second's IP and stops after a success.
func TestCaptureEgressIPFallbacksThroughEndpoints(t *testing.T) {
	p := mkProxy("h", 80, model.SchemeHTTP)
	ep := &fakeEgressProber{ips: map[string]string{
		"http://first/":  "",
		"http://second/": "203.0.113.55",
	}}
	got := captureEgressIP(context.Background(), ep, p, []string{"http://first/", "http://second/"}, time.Second)
	assert.Equal(t, "203.0.113.55", got)
	assert.Equal(t, 2, ep.calls) // tried first (fail), then second (success).
}

// fakeEgressProber is a minimal EgressProber for captureEgressIP tests.
type fakeEgressProber struct {
	ips   map[string]string
	calls int
}

func (f *fakeEgressProber) Egress(_ context.Context, _ model.Proxy, echoURL string, _ time.Duration) (string, error) {
	f.calls++
	if ip, ok := f.ips[echoURL]; ok && ip != "" {
		return ip, nil
	}
	return "", fmt.Errorf("no ip")
}

// Probe satisfies Prober so fakeEgressProber can be passed to captureEgressIP (which
// accepts a Prober and type-asserts EgressProber). Unused in the egress path.
func (f *fakeEgressProber) Probe(_ context.Context, _ model.Proxy, _ string, _ time.Duration) (Result, error) {
	return Result{}, fmt.Errorf("not used")
}

// hostPortOf extracts host and port (as int) from an http(s) test-server URL.
func hostPortOf(rawURL string) (string, int) {
	u, err := url.Parse(rawURL)
	if err != nil {
		panic(err)
	}
	port, _ := strconv.Atoi(u.Port())
	if port == 0 && u.Scheme == "https" {
		port = 443
	}
	if port == 0 {
		port = 80
	}
	return u.Hostname(), port
}

// Ensure fakeEgressProber satisfies EgressProber.
var _ EgressProber = (*fakeEgressProber)(nil)

// --- Worktree 4: checker persists EgressIP onto the Proxy -------------------
//
// The checker must write the captured exit IP back onto p.EgressIP so the field
// is no longer always empty in the store. The chosen scheme: p.EgressIP is set
// ONLY when echo succeeded (egressIP != ""); when echo fails (no echoURLs, or
// the node can't reach any), egressIP is "" and p.EgressIP stays empty, meaning
// "exit IP unknown" — attributeCountry then falls back to the node's host IP
// for geo attribution only, and the empty EgressIP is what callers see.
//
// These tests drive the full public Check path with a stub doer (Probe succeeds,
// Measure returns bytes) and a stub EgressProber, so the echo capture runs and
// the EgressIP assignment is observable on the returned Proxy.

// egressProberDoer wraps a stubDoer so it satisfies Prober, Measurer AND
// EgressProber. The checker's echo path type-asserts the per-scheme prober to
// EgressProber; for http/https/socks5 the prober IS c.prober, so wiring the
// wrapper as c.prober (via WithDoer) routes both Probe/Measure to the stub doer
// and Egress to the stub echo prober.
type egressProberDoer struct {
	doer   *stubDoer
	egress EgressProber
}

func (e *egressProberDoer) Probe(ctx context.Context, p model.Proxy, target string, timeout time.Duration) (Result, error) {
	return e.doer.Probe(ctx, p, target, timeout)
}

func (e *egressProberDoer) Measure(ctx context.Context, p model.Proxy, target string, dlBytes int, timeout time.Duration) (int, error) {
	return e.doer.Measure(ctx, p, target, dlBytes, timeout)
}

func (e *egressProberDoer) Egress(ctx context.Context, p model.Proxy, echoURL string, timeout time.Duration) (string, error) {
	return e.egress.Egress(ctx, p, echoURL, timeout)
}

// Ensure egressProberDoer satisfies all three interfaces.
var _ Prober = (*egressProberDoer)(nil)
var _ Measurer = (*egressProberDoer)(nil)
var _ EgressProber = (*egressProberDoer)(nil)

// TestCheckerPersistsEgressIP_OnEchoSuccess verifies the check path stamps
// p.EgressIP with the echo-captured exit IP when echo succeeds. The probe
// succeeds (Result.EgressIP empty so the echo path runs), and the echo stub
// returns a known exit IP — that IP must land on the returned Proxy.EgressIP.
func TestCheckerPersistsEgressIP_OnEchoSuccess(t *testing.T) {
	p := mkProxy("egress-host", 8080, model.SchemeHTTP)
	doer := &stubDoer{
		results: map[string]Result{"egress-host": {LatencyMs: 50, Headers: http.Header{}}},
		dlBytes: map[string]int{"egress-host": 4096},
	}
	echo := &fakeEgressProber{ips: map[string]string{"http://echo/": "203.0.113.77"}}
	c := New(2, 5, "http://probe/", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&egressProberDoer{doer: doer, egress: echo}),
		WithEchoURLs([]string{"http://echo/"}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive, "probe succeeded -> node alive")
	assert.Equal(t, "203.0.113.77", out[0].EgressIP,
		"checker must stamp p.EgressIP with the echo-captured IP when echo succeeds")
}

// TestCheckerPersistsEgressIP_EmptyOnEchoFailure verifies the check path leaves
// p.EgressIP empty when echo fails (the echo endpoint returns no IP), so the
// host-IP fallback in attributeCountry is the only geo source and downstream
// callers see "exit IP unknown".
func TestCheckerPersistsEgressIP_EmptyOnEchoFailure(t *testing.T) {
	p := mkProxy("egress-host", 8080, model.SchemeHTTP)
	doer := &stubDoer{
		results: map[string]Result{"egress-host": {LatencyMs: 50, Headers: http.Header{}}},
		dlBytes: map[string]int{"egress-host": 4096},
	}
	echo := &fakeEgressProber{ips: map[string]string{"http://echo/": ""}} // echo returns no IP
	c := New(2, 5, "http://probe/", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&egressProberDoer{doer: doer, egress: echo}),
		WithEchoURLs([]string{"http://echo/"}),
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive, "probe succeeded -> node alive")
	assert.Equal(t, "", out[0].EgressIP,
		"checker must leave p.EgressIP empty when echo fails (exit IP unknown)")
}

// TestCheckerPersistsEgressIP_EmptyWhenNoEchoURLs verifies that with no echo
// endpoints configured, p.EgressIP stays empty even for a live node (the pool
// operator did not enable echo capture, so the exit IP is simply unknown).
func TestCheckerPersistsEgressIP_EmptyWhenNoEchoURLs(t *testing.T) {
	p := mkProxy("egress-host", 8080, model.SchemeHTTP)
	doer := &stubDoer{
		results: map[string]Result{"egress-host": {LatencyMs: 50, Headers: http.Header{}}},
		dlBytes: map[string]int{"egress-host": 4096},
	}
	echo := &fakeEgressProber{ips: map[string]string{"http://echo/": "203.0.113.77"}}
	c := New(2, 5, "http://probe/", 1024,
		WithDialer(&stubDialer{}),
		WithDoer(&egressProberDoer{doer: doer, egress: echo}),
		// no WithEchoURLs -> c.echoURLs stays nil
	)
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.True(t, out[0].Alive, "probe succeeded -> node alive")
	assert.Equal(t, "", out[0].EgressIP,
		"checker must leave p.EgressIP empty when no echo endpoints are configured")
}
