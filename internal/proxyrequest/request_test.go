package proxyrequest

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestRequestThroughProxyHasBoundedOutputAndNoRedirect(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Set-Cookie", "secret=value")
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/other", 302)
			return
		}
		w.WriteHeader(403)
		io.WriteString(w, "<script>alert('x')</script>"+strings.Repeat("x", 70*1024))
	}))
	defer target.Close()
	var connections atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connections.Add(1)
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
		done := make(chan struct{})
		go func() { io.Copy(up, rw); up.Close(); close(done) }()
		io.Copy(conn, up)
		conn.Close()
		<-done
	}))
	defer proxy.Close()
	host, port, _ := net.SplitHostPort(proxy.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	p := model.Proxy{Host: host, Port: n, Scheme: "http"}
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	ctx := netguard.WithPolicy(context.Background(), policy)
	result := Run(ctx, p, Input{URL: target.URL, Method: "GET"}, policy)
	require.Empty(t, result.Error)
	require.Equal(t, 403, result.Status)
	require.True(t, result.Truncated)
	require.Len(t, result.Body, 65536)
	require.Empty(t, result.Headers.Get("Set-Cookie"))
	require.Contains(t, result.Timings, "proxyConnect")
	require.Contains(t, result.Timings, "total")
	require.NotContains(t, result.Timings, "tls")
	result = Run(ctx, p, Input{URL: target.URL + "/redirect", Method: "GET"}, policy)
	require.Equal(t, 302, result.Status)
	require.Equal(t, int32(2), hits.Load())
	result = Run(ctx, p, Input{URL: target.URL, Method: "HEAD"}, policy)
	require.Empty(t, result.Body)
	before := connections.Load()
	result = Run(ctx, p, Input{URL: target.URL, Method: "GET"}, nil)
	require.NotEmpty(t, result.Error)
	require.Equal(t, before, connections.Load())
}

func TestRequestValidation(t *testing.T) {
	for _, input := range []Input{{URL: "file:///etc/hosts", Method: "GET"}, {URL: "https://example.test", Method: "POST"}, {URL: "https://example.test", Method: "GET", Headers: map[string]string{"Proxy-Authorization": "secret"}}, {URL: "https://example.test", Method: "GET", Headers: map[string]string{"Test": "one\r\ntwo"}}} {
		require.Error(t, input.Validate())
	}
}
