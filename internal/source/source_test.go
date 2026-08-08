package source

import (
	"context"
	"errors"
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
