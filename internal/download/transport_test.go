package download

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestProxyResolvesDomainWithoutLocalDNS(t *testing.T) {
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != "not-in-local-dns.invalid" {
			t.Errorf("unexpected host %q", r.Host)
		}
		io.WriteString(w, "source body")
	}))
	defer proxy.Close()
	tr, err := New(nil, proxy.URL)
	require.NoError(t, err)
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: time.Second}
	r, err := c.Get("http://not-in-local-dns.invalid/feed")
	require.NoError(t, err)
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	require.NoError(t, err)
	require.Equal(t, "source body", string(body))
	require.Equal(t, int32(1), calls.Load())
}

func TestHTTPSConnectKeepsDomainAndCertificateVerification(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tls source") }))
	defer origin.Close()
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "example.com:443" {
			t.Errorf("unexpected CONNECT %s %s", r.Method, r.Host)
			w.WriteHeader(400)
			return
		}
		connects.Add(1)
		up, err := net.Dial("tcp", origin.Listener.Addr().String())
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
		rw.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
		rw.Flush()
		done := make(chan struct{})
		go func() { io.Copy(up, rw); close(done) }()
		io.Copy(conn, up)
		conn.Close()
		<-done
	}))
	defer proxy.Close()
	tr, _ := New(nil, proxy.URL)
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	_, err := c.Get("https://example.com/feed")
	require.Error(t, err)
	certs := x509.NewCertPool()
	certs.AddCert(origin.Certificate())
	tr.base.TLSClientConfig = &tls.Config{RootCAs: certs, MinVersion: tls.VersionTLS12}
	r, err := c.Get("https://example.com/feed")
	require.NoError(t, err)
	r.Body.Close()
	require.Equal(t, int32(2), connects.Load())
}

func TestProxiedPrivateTargetsAndRedirectsAreBlocked(t *testing.T) {
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", 302)
	}))
	defer proxy.Close()
	tr, _ := New(nil, proxy.URL)
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: time.Second}
	for _, host := range []string{"127.0.0.1", "10.0.0.1", "198.18.0.8", "[::1]", "localhost", "service.local", "2130706433", "127.1", "0x7f000001"} {
		_, err := c.Get("http://" + host + "/feed")
		require.ErrorIs(t, err, netguard.ErrDenied, host)
	}
	require.Zero(t, requests.Load())
	_, err := c.Get("http://public.example/feed")
	require.ErrorIs(t, err, netguard.ErrDenied)
	require.Equal(t, int32(1), requests.Load())
}

func TestDirectPolicyAndProxyFailureDoNotBypass(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }))
	defer srv.Close()
	tr, _ := New(nil, "direct")
	defer tr.CloseIdleConnections()
	_, err := (&http.Client{Transport: tr, Timeout: time.Second}).Get(srv.URL)
	require.ErrorIs(t, err, netguard.ErrDenied)
	p, _ := netguard.New([]string{"127.0.0.1/32"})
	tr2, _ := New(p, "direct")
	defer tr2.CloseIdleConnections()
	r, err := (&http.Client{Transport: tr2, Timeout: time.Second}).Get(srv.URL)
	require.NoError(t, err)
	r.Body.Close()
	dead := httptest.NewServer(nil)
	dead.Close()
	tr3, _ := New(p, dead.URL)
	defer tr3.CloseIdleConnections()
	_, err = (&http.Client{Transport: tr3, Timeout: time.Second}).Get(srv.URL)
	require.Error(t, err)
	require.Equal(t, int32(1), calls.Load())
}

func TestSOCKSProxyReceivesDomain(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	done := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- "accept failed"
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(3 * time.Second))
		b := bufio.NewReader(c)
		head := make([]byte, 2)
		io.ReadFull(b, head)
		io.CopyN(io.Discard, b, int64(head[1]))
		c.Write([]byte{5, 0})
		h := make([]byte, 5)
		if _, err := io.ReadFull(b, h); err != nil || h[3] != 3 {
			done <- "not domain"
			return
		}
		host := make([]byte, int(h[4]))
		io.ReadFull(b, host)
		io.CopyN(io.Discard, b, 2)
		c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
		r, err := http.ReadRequest(b)
		if err != nil {
			done <- err.Error()
			return
		}
		r.Body.Close()
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
		done <- string(host)
	}()
	tr, _ := New(nil, "socks5://"+ln.Addr().String())
	defer tr.CloseIdleConnections()
	r, err := (&http.Client{Transport: tr, Timeout: 3 * time.Second}).Get("http://not-in-local-dns.invalid/feed")
	require.NoError(t, err)
	r.Body.Close()
	require.Equal(t, "not-in-local-dns.invalid", <-done)
}

func TestAutomaticSwitchIsAppliedPerRequest(t *testing.T) {
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "a") }))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "b") }))
	defer b.Close()
	tr, _ := New(nil, "direct")
	defer tr.CloseIdleConnections()
	current := a.URL
	tr.selectProxy = func(*http.Request) (*url.URL, error) { return url.Parse(current) }
	c := &http.Client{Transport: tr, Timeout: time.Second}
	for _, want := range []string{"a", "b"} {
		r, err := c.Get("http://source.invalid/feed")
		require.NoError(t, err)
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		require.Equal(t, want, string(body))
		current = b.URL
	}
	tr.selectProxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	req, _ := http.NewRequestWithContext(context.Background(), "GET", "http://127.0.0.1/feed", strings.NewReader(""))
	_, err := c.Do(req)
	require.ErrorIs(t, err, netguard.ErrDenied)
}
