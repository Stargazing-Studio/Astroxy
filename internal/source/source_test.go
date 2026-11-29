package source

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// stubFetcher returns a fixed body for any URL, used to test the Fetch method
// without network access.
type stubFetcher struct {
	body []byte
	err  error
}

func (s *stubFetcher) Fetch(_ context.Context, _ string) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.body, nil
}

// --- listparser ------------------------------------------------------------

func TestParseListBasic(t *testing.T) {
	body := "# comment\n1.2.3.4:8080\n5.6.7.8:3128 http\n9.9.9.9:1080 socks5\n\n"
	out := ParseList(body, model.SchemeHTTP, "test")
	require.Len(t, out, 3)
	assert.Equal(t, "1.2.3.4", out[0].Host)
	assert.Equal(t, 8080, out[0].Port)
	assert.Equal(t, model.SchemeHTTP, out[0].Scheme)
	assert.Equal(t, model.SchemeHTTP, out[1].Scheme)
	assert.Equal(t, model.SchemeSocks5, out[2].Scheme)
}

func TestParseListIgnoresBadLines(t *testing.T) {
	body := "notanip\n1.2.3.4:notaport\n1.2.3.4:8080\n:80\n1.2.3.4:0\n"
	out := ParseList(body, model.SchemeHTTP, "test")
	require.Len(t, out, 1)
	assert.Equal(t, 8080, out[0].Port)
}

func TestParseListIPv6(t *testing.T) {
	out := ParseList("[::1]:8080\n", model.SchemeHTTP, "test")
	require.Len(t, out, 1)
	assert.Equal(t, "::1", out[0].Host)
	assert.Equal(t, 8080, out[0].Port)
}

func TestListParserFetch(t *testing.T) {
	body := "1.1.1.1:80\n2.2.2.2:80 socks5\n"
	s := &ListParser{Name_: "lp", URL: "http://x", Scheme: "http", Fetcher: &stubFetcher{body: []byte(body)}}
	out, err := s.Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, "lp", s.Name())
}

func TestListParserFetchError(t *testing.T) {
	s := &ListParser{Name_: "lp", URL: "http://x", Scheme: "http",
		Fetcher: &stubFetcher{err: errors.New("boom")}}
	_, err := s.Fetch(context.Background())
	assert.Error(t, err)
}

// --- clashyaml -------------------------------------------------------------

func TestParseClashYAML(t *testing.T) {
	body := []byte(`
proxies:
  - name: "h1"
    type: http
    server: 1.2.3.4
    port: 8080
  - name: "s1"
    type: socks5
    server: 5.6.7.8
    port: 1080
    username: u
    password: p
  - name: "ss1"
    type: ss
    server: 9.9.9.9
    port: 8388
    cipher: aes-256-gcm
    password: secret
  - name: "bad"
    type: unknown
    server: 1.1.1.1
    port: 80
  - name: "hy2-1"
    type: hysteria2
    server: h2.example
    port: 443
    password: h2pw
    sni: h2.example
    skip-cert-verify: true
    up: "100 Mbps"
    down: "200 Mbps"
    obfs: salamander
    obfs-password: obpw
  - name: "anytls-1"
    type: anytls
    server: atls.example
    port: 8443
    password: atpw
    sni: atls.example
    client-id: cid1
    idle-sessions: 3
`)
	out, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, out, 5) // unknown type dropped
	assert.Equal(t, "1.2.3.4", out[0].Host)
	assert.Equal(t, 8080, out[0].Port)
	assert.Equal(t, model.SchemeHTTP, out[0].Scheme)
	assert.Equal(t, model.SchemeSocks5, out[1].Scheme)
	assert.Equal(t, "u", out[1].Username)
	assert.Equal(t, "p", out[1].Password)
	assert.Equal(t, model.SchemeSS, out[2].Scheme)
	assert.Equal(t, "secret", out[2].Password)
	require.NotNil(t, out[2].Transport)
	assert.Equal(t, "aes-256-gcm", out[2].Transport.Cipher)
	// hy2
	assert.Equal(t, model.SchemeHysteria2, out[3].Scheme)
	assert.Equal(t, "h2pw", out[3].Password)
	require.NotNil(t, out[3].Transport)
	assert.Equal(t, "h2.example", out[3].Transport.SNI)
	assert.True(t, out[3].Transport.SkipCert)
	assert.Equal(t, "salamander", out[3].Transport.Obfs)
	assert.Equal(t, "obpw", out[3].Transport.ObfsPassword)
	assert.Equal(t, "100 Mbps", out[3].Transport.Up)
	// anytls
	assert.Equal(t, model.SchemeAnyTLS, out[4].Scheme)
	assert.Equal(t, "atpw", out[4].Password)
	require.NotNil(t, out[4].Transport)
	assert.Equal(t, "atls.example", out[4].Transport.SNI)
	assert.Equal(t, "cid1", out[4].Transport.ClientID)
	assert.Equal(t, 3, out[4].Transport.IdleSessions)
}

func TestParseClashYAMLBad(t *testing.T) {
	_, err := ParseClashYAML([]byte("proxies: ["), "clash")
	assert.Error(t, err)
}

func TestClashYAMLFetch(t *testing.T) {
	body := []byte("proxies:\n  - name: a\n    type: http\n    server: 1.1.1.1\n    port: 80\n")
	s := &ClashYAML{Name_: "clash", URL: "http://x", Fetcher: &stubFetcher{body: body}}
	out, err := s.Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "clash", s.Name())
}

func TestParseClashVless(t *testing.T) {
	body := []byte(`
proxies:
  - name: vless1
    type: vless
    server: vless.example.com
    port: 443
    uuid: b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12
    network: tcp
    tls: true
    servername: real.example.com
    flow: xtls-rprx-vision
    client-fingerprint: chrome
    alpn: [h2, http/1.1]
`)
	out, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "vless.example.com", out[0].Host)
	assert.Equal(t, 443, out[0].Port)
	assert.Equal(t, model.SchemeVLESS, out[0].Scheme)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "tcp", out[0].Transport.Network)
	assert.True(t, out[0].Transport.TLS)
	assert.Equal(t, "real.example.com", out[0].Transport.SNI)
	assert.Equal(t, "xtls-rprx-vision", out[0].Transport.Flow)
	assert.Equal(t, "chrome", out[0].Transport.Fingerprint)
	assert.Equal(t, []string{"h2", "http/1.1"}, out[0].Transport.ALPN)
}

func TestParseClashVlessReality(t *testing.T) {
	body := []byte(`
proxies:
  - name: vless1
    type: vless
    server: vless.example.com
    port: 443
    uuid: b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12
    network: tcp
    tls: true
    servername: real.example.com
    client-fingerprint: chrome
    alpn: [h2, http/1.1]
    reality-opts:
      public-key: BBBB
      short-id: ab12cd34
      spider-x: "/"
`)
	out, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeVLESS, out[0].Scheme)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "BBBB", out[0].Transport.PublicKey)
	assert.Equal(t, "ab12cd34", out[0].Transport.ShortID)
	assert.Equal(t, "/", out[0].Transport.SPX)
}

func TestParseClashTuic(t *testing.T) {
	body := []byte(`
proxies:
  - name: tuic1
    type: tuic
    server: tuic.example.com
    port: 8443
    uuid: b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12
    password: secretpass
    sni: real.example.com
    skip-cert-verify: true
    alpn: [h3]
`)
	out, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "tuic.example.com", out[0].Host)
	assert.Equal(t, 8443, out[0].Port)
	assert.Equal(t, model.SchemeTUIC, out[0].Scheme)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", out[0].Password)
	assert.Equal(t, "secretpass", out[0].Username)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "real.example.com", out[0].Transport.SNI)
	assert.True(t, out[0].Transport.SkipCert)
	assert.Equal(t, []string{"h3"}, out[0].Transport.ALPN)
}

// --- v2base64 --------------------------------------------------------------

func TestParseV2Base64Plaintext(t *testing.T) {
	// Already-decoded URI lines should still parse via fallback.
	body := []byte("ss://YWVzLTI1Ni1nY206cGFzcw==@1.2.3.4:8388\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "1.2.3.4", out[0].Host)
	assert.Equal(t, 8388, out[0].Port)
	assert.Equal(t, model.SchemeSS, out[0].Scheme)
}

func TestParseV2Trojan(t *testing.T) {
	body := []byte("trojan://secret@10.0.0.1:443\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "10.0.0.1", out[0].Host)
	assert.Equal(t, 443, out[0].Port)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	assert.Equal(t, "secret", out[0].Password)
	// trojan now always carries a Transport (even if empty) for sni/alpn/ws/grpc.
	require.NotNil(t, out[0].Transport)
}

func TestParseV2Vmess(t *testing.T) {
	// Build a minimal vmess:// base64(json) URI.
	//nolint:errchkjson // intentional for test fixture
	jsonBody := []byte(`{"add":"8.8.8.8","port":443,"id":"uuid-123"}`)
	enc := base64StdEncode(jsonBody)
	body := []byte("vmess://" + enc + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "8.8.8.8", out[0].Host)
	assert.Equal(t, 443, out[0].Port)
	assert.Equal(t, model.SchemeVMess, out[0].Scheme)
	assert.Equal(t, "uuid-123", out[0].Password)
}

func TestV2Base64Fetch(t *testing.T) {
	body := []byte("trojan://pw@1.1.1.1:443\n")
	s := &V2Base64{Name_: "v2", URL: "http://x", Fetcher: &stubFetcher{body: body}}
	out, err := s.Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "v2", s.Name())
}

func TestParseV2Hy2(t *testing.T) {
	body := []byte("hysteria2://letmein@example.com:443/?sni=real.example.com&insecure=1&obfs=salamander&obfs-password=xyz&up=100 Mbps&down=200 Mbps#node\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "example.com", out[0].Host)
	assert.Equal(t, 443, out[0].Port)
	assert.Equal(t, model.SchemeHysteria2, out[0].Scheme)
	assert.Equal(t, "letmein", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "real.example.com", out[0].Transport.SNI)
	assert.True(t, out[0].Transport.SkipCert)
	assert.Equal(t, "salamander", out[0].Transport.Obfs)
	assert.Equal(t, "xyz", out[0].Transport.ObfsPassword)
	assert.Equal(t, "100 Mbps", out[0].Transport.Up)
	assert.Equal(t, "200 Mbps", out[0].Transport.Down)
}

func TestParseV2Hy2ShortScheme(t *testing.T) {
	// hy2:// alias + default port when omitted.
	body := []byte("hy2://pw@host.example/\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeHysteria2, out[0].Scheme)
	assert.Equal(t, 443, out[0].Port)
}

func TestParseV2AnyTLS(t *testing.T) {
	body := []byte("anytls://letmein@example.com/?sni=real.example.com&insecure=1&clientid=abc#node\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "example.com", out[0].Host)
	assert.Equal(t, 443, out[0].Port) // default port
	assert.Equal(t, model.SchemeAnyTLS, out[0].Scheme)
	assert.Equal(t, "letmein", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "real.example.com", out[0].Transport.SNI)
	assert.True(t, out[0].Transport.SkipCert)
	assert.Equal(t, "abc", out[0].Transport.ClientID)
}

func TestParseV2Vless(t *testing.T) {
	body := []byte("vless://b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12@example.com:8443/?type=tcp&security=tls&sni=real.example.com&flow=xtls-rprx-vision&fp=chrome&alpn=h2,http/1.1#node\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "example.com", out[0].Host)
	assert.Equal(t, 8443, out[0].Port)
	assert.Equal(t, model.SchemeVLESS, out[0].Scheme)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "tcp", out[0].Transport.Network)
	assert.True(t, out[0].Transport.TLS)
	assert.Equal(t, "real.example.com", out[0].Transport.SNI)
	assert.Equal(t, "xtls-rprx-vision", out[0].Transport.Flow)
	assert.Equal(t, "chrome", out[0].Transport.Fingerprint)
	assert.Equal(t, []string{"h2", "http/1.1"}, out[0].Transport.ALPN)
}

func TestParseV2VlessReality(t *testing.T) {
	body := []byte("vless://b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12@example.com:443/?security=reality&pbk=BBBB&sid=ab12cd34&spx=%2F&fp=firefox#node\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeVLESS, out[0].Scheme)
	require.NotNil(t, out[0].Transport)
	assert.True(t, out[0].Transport.TLS) // security=reality implies tls
	assert.Equal(t, "BBBB", out[0].Transport.PublicKey)
	assert.Equal(t, "ab12cd34", out[0].Transport.ShortID)
	assert.Equal(t, "/", out[0].Transport.SPX)
	assert.Equal(t, "firefox", out[0].Transport.Fingerprint)
}

func TestParseV2Tuic(t *testing.T) {
	body := []byte("tuic://b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12:secretpass@example.com:8443/?sni=real.example.com&allowInsecure=1&alpn=h3#node\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "example.com", out[0].Host)
	assert.Equal(t, 8443, out[0].Port)
	assert.Equal(t, model.SchemeTUIC, out[0].Scheme)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", out[0].Password)
	assert.Equal(t, "secretpass", out[0].Username)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "real.example.com", out[0].Transport.SNI)
	assert.True(t, out[0].Transport.SkipCert)
	assert.Equal(t, []string{"h3"}, out[0].Transport.ALPN)
}

// --- geonode ---------------------------------------------------------------

func TestParseGeoNode(t *testing.T) {
	body := []byte(`{"data":[{"ip":"1.2.3.4","port":8080,"type":["http"]},{"ip":"5.6.7.8","port":1080,"type":["socks5"]}]}`)
	out, err := ParseGeoNode(body)
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, "1.2.3.4", out[0].Host)
	assert.Equal(t, model.SchemeHTTP, out[0].Scheme)
	assert.Equal(t, model.SchemeSocks5, out[1].Scheme)
}

func TestParseGeoNodeSkipsBad(t *testing.T) {
	body := []byte(`{"data":[{"ip":"","port":0},{"ip":"1.2.3.4","port":80}]}`)
	out, err := ParseGeoNode(body)
	require.NoError(t, err)
	require.Len(t, out, 1)
}

func TestGeoNodeFetch(t *testing.T) {
	body := []byte(`{"data":[{"ip":"1.1.1.1","port":80}]}`)
	s := &GeoNode{Name_: "geo", URL: "http://x", Fetcher: &stubFetcher{body: body}}
	out, err := s.Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "geo", s.Name())
}

// --- HTTPFetcher bounded read (F1) ------------------------------------------

// httpBodyServer returns a server that writes n bytes of 'a' then closes.
func httpBodyServer(n int64) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, io.LimitReader(neverEnding('a'), n))
	}))
}

// neverEnding is an io.Reader that returns the same byte forever, used to feed
// a known-length body into the test server.
type neverEnding byte

func (n neverEnding) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(n)
	}
	return len(p), nil
}

// TestHTTPFetcherBoundedBody verifies the F1 fix: HTTPFetcher.Fetch caps the
// response body at maxSourceBodyBytes and returns an error when the body
// exceeds the cap, rather than exhausting process memory.
func TestHTTPFetcherBoundedBody(t *testing.T) {
	// A body exactly at the cap is accepted.
	srv := httpBodyServer(maxSourceBodyBytes)
	defer srv.Close()
	f := &HTTPFetcher{Client: srv.Client()}
	data, err := f.Fetch(context.Background(), srv.URL)
	require.NoError(t, err)
	assert.EqualValues(t, maxSourceBodyBytes, int64(len(data)))

	// A body one byte over the cap is rejected.
	srv2 := httpBodyServer(maxSourceBodyBytes + 1)
	defer srv2.Close()
	_, err = f.Fetch(context.Background(), srv2.URL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds")
}

// TestHTTPFetcherSmallBody verifies a normal small body is returned verbatim.
func TestHTTPFetcherSmallBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	f := &HTTPFetcher{Client: srv.Client()}
	data, err := f.Fetch(context.Background(), srv.URL)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
}

// TestHTTPFetcherBlocksRedirectToLoopback is the regression guard for the P3
// SSRF redirect defence-in-depth fix: HTTPFetcher with the safe default client
// (Client == nil, or constructed via NewHTTPFetcher) must NOT follow a 3xx
// redirect to a loopback/private address. A fetched source URL that responds
// 302 Location: http://127.0.0.1:<port>/ would otherwise let a hostile source
// SSRF the operator's loopback services; entry.IsBlockedURL (reused from
// SubscriptionFetcher) rejects the redirect target.
//
// The test stands up an httptest.Server that 302-redirects to the loopback
// address of a second httptest.Server, constructs an HTTPFetcher with a nil
// Client (so the package-level safe default with CheckRedirect is used), and
// asserts Fetch returns an error (redirect blocked) rather than following it.
//
// NOTE: a "legitimate public-style 302 IS followed" positive test cannot be
// expressed via httptest.Server here because httptest binds to 127.0.0.1 and
// entry.IsBlockedURL (correctly) rejects loopback. The blocked-redirect
// assertion is the load-bearing one; the legitimate-redirect path is exercised
// in production by the source fetcher following normal http→https upgrades.
func TestHTTPFetcherBlocksRedirectToLoopback(t *testing.T) {
	// The target server: if the redirect WERE followed, this handler would
	// be reached and return a body containing "REACHED-LOOPBACK".
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("REACHED-LOOPBACK"))
	}))
	defer target.Close()

	// The redirecting server: 302 to the loopback target URL.
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	// HTTPFetcher with Client == nil uses the package-level safeHTTPFetcher,
	// whose CheckRedirect re-runs entry.IsBlockedURL on every redirect target.
	client := *safeHTTPFetcher
	client.Transport = redirector.Client().Transport
	f := &HTTPFetcher{Client: &client, UserAgent: "test"}
	_, err := f.Fetch(context.Background(), redirector.URL)
	require.Error(t, err, "redirect to loopback must be blocked, not followed")
	assert.Contains(t, err.Error(), "entry:",
		"block must come from entry.IsBlockedURL, got: %v", err)
}

// TestHTTPFetcherNewHTTPFetcherBlocksRedirect covers the constructor path:
// NewHTTPFetcher returns an HTTPFetcher whose Client is the package-level safe
// default with CheckRedirect, so a 3xx to a loopback address is blocked there
// too. This guards the migration path where callers use NewHTTPFetcher instead
// of constructing &HTTPFetcher{Client: http.DefaultClient, ...} directly.
func TestHTTPFetcherNewHTTPFetcherBlocksRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("REACHED-LOOPBACK"))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	f := NewHTTPFetcher("test")
	require.NotNil(t, f.Client, "NewHTTPFetcher must wire the safe default client")
	client := *f.Client
	client.Transport = redirector.Client().Transport
	f.Client = &client
	_, err := f.Fetch(context.Background(), redirector.URL)
	require.Error(t, err, "NewHTTPFetcher must block redirect to loopback")
	assert.Contains(t, err.Error(), "entry:",
		"block must come from entry.IsBlockedURL, got: %v", err)
}
