package proxydial

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

func TestHTTPSProxyHonorsTransportTLSOptions(t *testing.T) {
	state := make(chan tls.ConnectionState, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		state <- *r.TLS
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\nready")
		_ = rw.Flush()
	}))
	defer srv.Close()
	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	p := model.Proxy{Host: host, Port: n, Scheme: model.SchemeHTTPS,
		Transport: &model.Transport{SNI: "proxy.example", SkipCert: true, ALPN: []string{"http/1.1"}}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	policy, err := netguard.New([]string{"127.0.0.1/32"})
	require.NoError(t, err)
	ctx = netguard.WithPolicy(ctx, policy)
	conn, err := DialContext(ctx, p, "target.example:443")
	require.NoError(t, err)
	defer conn.Close()
	data := make([]byte, len("ready"))
	_, err = io.ReadFull(conn, data)
	require.NoError(t, err)
	assert.Equal(t, "ready", string(data))
	got := <-state
	assert.Equal(t, "proxy.example", got.ServerName)
	assert.Equal(t, "http/1.1", got.NegotiatedProtocol)
}

func TestSocks5ProxySupportsTLS(t *testing.T) {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{selfSignedCert(t)}, MinVersion: tls.VersionTLS12})
	require.NoError(t, err)
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		greeting := make([]byte, 3)
		if _, err = io.ReadFull(conn, greeting); err == nil {
			_, err = conn.Write([]byte{5, 0})
		}
		if err == nil {
			header := make([]byte, 5)
			_, err = io.ReadFull(conn, header)
			if err == nil {
				_, err = io.CopyN(io.Discard, conn, int64(header[4])+2)
			}
		}
		if err == nil {
			_, err = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
		}
		done <- err
	}()
	host, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	p := model.Proxy{Host: host, Port: n, Scheme: model.SchemeSocks5, Transport: &model.Transport{TLS: true, SkipCert: true}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, err := DialContext(ctx, p, "target.example:443")
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, <-done)
}
