package checker

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestScenarioHTTPSProxyPreservesCertificateValidation(t *testing.T) {
	var tunneled atomic.Bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := "1.1.1.1"
		if tunneled.Load() {
			origin = "8.8.8.8"
		}
		io.WriteString(w, `{"origin":"`+origin+`","headers":{"User-Agent":"Go-http-client/1.1"}}`)
	}))
	defer target.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer up.Close()
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		tunneled.Store(true)
		io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		done := make(chan struct{})
		go func() { io.Copy(up, rw); up.Close(); close(done) }()
		io.Copy(conn, up)
		conn.Close()
		<-done
	}))
	defer proxy.Close()
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	runner := newScenarioRunner(context.Background(), nil, policy)
	defer runner.close()
	roots := x509.NewCertPool()
	roots.AddCert(target.Certificate())
	runner.direct.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
	ctx, cancel := context.WithTimeout(netguard.WithPolicy(context.Background(), policy), 3*time.Second)
	defer cancel()
	_, body, err := scenarioRequest(ctx, runner.direct, target.URL)
	require.NoError(t, err)
	baseline, _, ok := parseRequestEcho(body)
	require.True(t, ok)
	host, port, _ := net.SplitHostPort(proxy.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	client := runner.proxyClient(model.Proxy{Host: host, Port: n, Scheme: "http"})
	defer client.CloseIdleConnections()
	_, _, err = scenarioRequest(ctx, client, target.URL)
	require.Error(t, err)
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
	status, body, err := scenarioRequest(ctx, client, target.URL)
	require.NoError(t, err)
	require.Equal(t, 200, status)
	require.Equal(t, model.AnonymityElite, echoAnonymity(baseline, body))
}

func TestScenarioBaselineWaitCanBeCancelled(t *testing.T) {
	started := make(chan struct{})
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer target.Close()
	plan := model.ScenarioTemplate{Name: "echo", URL: target.URL, Kind: "request_echo", TimeoutSeconds: 15, TTLSeconds: 60}
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	runner := newScenarioRunner(context.Background(), []model.ScenarioTemplate{plan}, policy)
	defer runner.close()
	roots := x509.NewCertPool()
	roots.AddCert(target.Certificate())
	runner.direct.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); p := model.Proxy{}; runner.check(ctx, &p) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("baseline did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel waited for shared baseline")
	}
}

func TestScenarioClassificationDoesNotInventBusinessSuccess(t *testing.T) {
	plan := model.ScenarioTemplate{Kind: "http"}
	for _, tc := range []struct {
		code  int
		state string
	}{{200, "reachable"}, {401, "auth_required"}, {403, "access_denied"}, {429, "rate_limited"}, {302, "redirect"}, {500, "http_error"}} {
		require.Equal(t, tc.state, scenarioState(plan, tc.code, "arbitrary page"))
	}
	plan.SuccessStatus = 200
	plan.SuccessText = "expected"
	require.Equal(t, "response_mismatch", scenarioState(plan, 200, "advertisement"))
	require.Equal(t, "success", scenarioState(plan, 200, "expected result"))
	plan.RegionBlockedText = "explicit_region_block"
	require.Equal(t, "access_denied", scenarioState(plan, 403, "forbidden"))
	require.Equal(t, "region_restricted", scenarioState(plan, 403, "explicit_region_block"))
}

func TestScenarioRequestEchoNeedsBaselineAndRequestEvidence(t *testing.T) {
	for _, tc := range []struct{ baseline, body, want string }{
		{"", `{"origin":"8.8.8.8","headers":{}}`, model.AnonymityUnknown},
		{"1.1.1.1", `{"origin":"8.8.8.8"}`, model.AnonymityUnknown},
		{"1.1.1.1", `{"origin":"8.8.8.8","headers":{}}`, model.AnonymityElite},
		{"1.1.1.1", `{"origin":"8.8.8.8","headers":{"Via":"proxy"}}`, model.AnonymityAnonymous},
		{"1.1.1.1", `{"origin":"8.8.8.8","headers":{"X-Forwarded-For":"1.1.1.1, 9.9.9.9"}}`, model.AnonymityTransparent},
		{"1.1.1.1", `{"origin":"1.1.1.1","headers":{}}`, model.AnonymityTransparent},
		{"1.1.1.1", `{"origin":"not-an-ip","headers":{}}`, model.AnonymityUnknown},
	} {
		require.Equal(t, tc.want, echoAnonymity(tc.baseline, []byte(tc.body)))
	}
}

func TestScenariosUseProxyAndPreserveConnectivity(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth":
			w.WriteHeader(401)
		case "/limited":
			w.WriteHeader(429)
		case "/large":
			io.WriteString(w, strings.Repeat("x", 64*1024+1))
		default:
			io.WriteString(w, "business-ok")
		}
	}))
	defer target.Close()
	var wg sync.WaitGroup
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer up.Close()
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		wg.Add(1)
		go func() { defer wg.Done(); io.Copy(up, rw); up.Close() }()
		io.Copy(conn, up)
	}))
	defer func() { proxy.Close(); wg.Wait() }()
	host, port, _ := net.SplitHostPort(proxy.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	plans := []model.ScenarioTemplate{}
	for _, path := range []string{"/auth", "/limited", "/ok", "/large"} {
		plans = append(plans, model.ScenarioTemplate{Name: path, URL: target.URL + path, Kind: "http", TimeoutSeconds: 1, TTLSeconds: 60, SuccessText: "business-ok"})
	}
	policy, err := netguard.New([]string{"127.0.0.1/32"})
	require.NoError(t, err)
	runner := newScenarioRunner(context.Background(), plans, policy)
	defer runner.close()
	p := model.Proxy{Host: host, Port: n, Scheme: "http", Alive: true}
	runner.check(netguard.WithPolicy(context.Background(), policy), &p)
	require.True(t, p.Alive)
	require.Len(t, p.Scenarios, 4)
	for i, want := range []string{"auth_required", "rate_limited", "success", "network_error"} {
		require.Equal(t, want, p.Scenarios[i].State)
	}
	require.Contains(t, p.Scenarios[3].Error, "64 KiB")
	blocked := newScenarioRunner(context.Background(), plans, nil)
	defer blocked.close()
	blocked.check(context.Background(), &p)
	require.Contains(t, p.Scenarios[0].Error, "not permitted")
}

func TestScenarioRedirectIsNotFollowed(t *testing.T) {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; http.Redirect(w, r, "/other", 302) }))
	defer server.Close()
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	runner := newScenarioRunner(context.Background(), nil, policy)
	defer runner.close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	status, _, err := scenarioRequest(ctx, runner.direct, server.URL)
	require.NoError(t, err)
	require.Equal(t, 302, status)
	require.Equal(t, 1, hits)
}
