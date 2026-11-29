package proxyrequest

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

type Input struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
}

func (in Input) Validate() error {
	u, err := url.Parse(in.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(in.URL) > 2048 || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("target must be HTTP(S) without credentials or fragments")
	}
	if in.Method != "GET" && in.Method != "HEAD" {
		return fmt.Errorf("only GET and HEAD are supported")
	}
	if len(in.Headers) > 16 {
		return fmt.Errorf("at most 16 request headers")
	}
	for name, value := range in.Headers {
		if len(name) > 128 || len(value) > 4096 || strings.ContainsAny(name+value, "\r\n") {
			return fmt.Errorf("invalid request header")
		}
		switch strings.ToLower(name) {
		case "host", "connection", "content-length", "transfer-encoding", "proxy-authorization", "proxy-connection", "upgrade", "trailer":
			return fmt.Errorf("header %s is managed by the client", name)
		}
	}
	return nil
}

type Certificate struct {
	Subject  string    `json:"subject"`
	Issuer   string    `json:"issuer"`
	Expires  time.Time `json:"expires"`
	Protocol string    `json:"protocol"`
}
type Result struct {
	Status      int              `json:"status"`
	Headers     http.Header      `json:"headers"`
	Body        string           `json:"body"`
	Truncated   bool             `json:"truncated"`
	Binary      bool             `json:"binary"`
	Error       string           `json:"error,omitempty"`
	Timings     map[string]int64 `json:"timings"`
	Certificate *Certificate     `json:"certificate,omitempty"`
}

func Run(ctx context.Context, p model.Proxy, in Input, targetPolicy *netguard.Policy) Result {
	start := time.Now()
	result := Result{Timings: map[string]int64{}, Headers: http.Header{}}
	var mu sync.Mutex
	record := func(name string, at time.Time) {
		mu.Lock()
		result.Timings[name] = time.Since(at).Milliseconds()
		mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if targetPolicy == nil {
		targetPolicy, _ = netguard.New(nil)
	}
	tr := &http.Transport{DisableKeepAlives: true, ForceAttemptHTTP2: false, MaxResponseHeaderBytes: 32 << 10}
	defer tr.CloseIdleConnections()
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		began := time.Now()
		ips, err := targetPolicy.Resolve(ctx, host)
		record("dns", began)
		if err != nil {
			return nil, err
		}
		began = time.Now()
		conn, err := proxydial.DialContext(ctx, p, net.JoinHostPort(ips[0].String(), port))
		record("proxyConnect", began)
		return conn, err
	}
	var tlsStarted, written time.Time
	trace := &httptrace.ClientTrace{TLSHandshakeStart: func() { mu.Lock(); tlsStarted = time.Now(); mu.Unlock() }, TLSHandshakeDone: func(tls.ConnectionState, error) { mu.Lock(); began := tlsStarted; mu.Unlock(); record("tls", began) }, WroteRequest: func(httptrace.WroteRequestInfo) { mu.Lock(); written = time.Now(); mu.Unlock() }, GotFirstResponseByte: func() {
		mu.Lock()
		began := written
		mu.Unlock()
		if !began.IsZero() {
			record("firstByte", began)
		}
	}}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), in.Method, in.URL, nil)
	if err == nil {
		for name, value := range in.Headers {
			req.Header.Set(name, value)
		}
		client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		var resp *http.Response
		resp, err = client.Do(req)
		if err == nil {
			defer resp.Body.Close()
			result.Status = resp.StatusCode
			for name, values := range resp.Header {
				switch strings.ToLower(name) {
				case "set-cookie", "authorization", "proxy-authorization", "cookie":
					continue
				}
				result.Headers[name] = values
			}
			if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
				cert := resp.TLS.PeerCertificates[0]
				result.Certificate = &Certificate{Subject: cert.Subject.String(), Issuer: cert.Issuer.String(), Expires: cert.NotAfter, Protocol: tls.VersionName(resp.TLS.Version)}
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
			err = readErr
			result.Truncated = len(body) > 64*1024
			if result.Truncated {
				body = body[:64*1024]
			}
			kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
			result.Binary = !utf8.Valid(body) || kind != "" && !strings.HasPrefix(kind, "text/") && !strings.Contains(kind, "json") && !strings.Contains(kind, "xml") && kind != "application/javascript"
			if !result.Binary {
				result.Body = string(body)
			}
		}
	}
	if err != nil {
		if wrapped, ok := err.(*url.Error); ok {
			err = wrapped.Err
		}
		result.Error = err.Error()
		if len(result.Error) > 1024 {
			result.Error = result.Error[:1024]
		}
	}
	record("total", start)
	return result
}
