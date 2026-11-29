package source

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// --- SS method / Username (H1 fix) -----------------------------------------

// TestParseSSUsernameEmpty verifies parseSS does NOT put the SS method into the
// Username field (H1 fix). The method lives in Transport.Cipher; SS has no
// username.
func TestParseSSUsernameEmpty(t *testing.T) {
	body := []byte("ss://YWVzLTI1Ni1nY206cGFzcw==@1.2.3.4:8388\n") // base64("aes-256-gcm:pass")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Empty(t, out[0].Username, "SS must not set Username (method belongs in Transport.Cipher)")
	assert.Equal(t, "pass", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "aes-256-gcm", out[0].Transport.Cipher)
}

// TestParseSSRoundtripWithClashYAML verifies an SS node parsed from v2base64
// and from clashyaml have the same Username (empty) so dedup keeps the right one.
func TestParseSSRoundtripWithClashYAML(t *testing.T) {
	// v2base64 form.
	v2Body := []byte("ss://YWVzLTI1Ni1nY206cGFzcw==@1.2.3.4:8388#name\n")
	v2Out, err := ParseV2Base64(v2Body, "v2")
	require.NoError(t, err)
	require.Len(t, v2Out, 1)

	// clashyaml form (no username field for ss).
	clashBody := []byte(`
proxies:
  - name: name
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: pass
`)
	clashOut, err := ParseClashYAML(clashBody, "clash")
	require.NoError(t, err)
	require.Len(t, clashOut, 1)

	// Both must have empty Username so dedup is consistent.
	assert.Empty(t, v2Out[0].Username)
	assert.Empty(t, clashOut[0].Username)
	assert.Equal(t, v2Out[0].Password, clashOut[0].Password)
	assert.Equal(t, v2Out[0].Transport.Cipher, clashOut[0].Transport.Cipher)
}

// --- TUIC password round-trip (H2 fix) -------------------------------------

// TestTuicPasswordRoundTrip verifies a TUIC node parsed from a v2base64 URI,
// re-emitted through the Clash builder, and re-parsed, retains its password.
func TestTuicPasswordRoundTrip(t *testing.T) {
	uri := "tuic://b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12:secretpass@example.com:8443/?sni=real.example.com&allowInsecure=1&alpn=h3#node"
	body := []byte(uri + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)

	rp := out[0]
	assert.Equal(t, "secretpass", rp.Username, "password should be in Username after parseTuic")
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", rp.Password)

	// Convert to model.Proxy and Generate clash YAML.
	p := model.Proxy{
		Host:      rp.Host,
		Port:      rp.Port,
		Scheme:    rp.Scheme,
		Password:  rp.Password,
		Username:  rp.Username,
		Raw:       "node",
		Alive:     true,
		Transport: rp.Transport,
	}
	yaml, err := clash.Generate([]model.Proxy{p}, clash.Options{})
	require.NoError(t, err)

	// Re-parse the generated YAML; the password must round-trip.
	reOut, err := ParseClashYAML(yaml, "clash")
	require.NoError(t, err)
	require.Len(t, reOut, 1)
	assert.Equal(t, model.SchemeTUIC, reOut[0].Scheme)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", reOut[0].Password, "uuid must round-trip")
	assert.Equal(t, "secretpass", reOut[0].Username, "tuic password must round-trip via clash YAML")
}

// --- parseTrojan no port (M2 fix) ------------------------------------------

// TestParseV2TrojanNoPort verifies a trojan URI without a port defaults to 443.
func TestParseV2TrojanNoPort(t *testing.T) {
	body := []byte("trojan://secret@example.com/\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "example.com", out[0].Host)
	assert.Equal(t, 443, out[0].Port, "trojan without port must default to 443")
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	assert.Equal(t, "secret", out[0].Password)
}

// TestParseV2TrojanWithPort verifies a trojan URI with an explicit port works.
func TestParseV2TrojanWithPort(t *testing.T) {
	body := []byte("trojan://secret@example.com:8443/\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, 8443, out[0].Port)
}

// --- vmess legacy JSON variants (test #9) ----------------------------------

// TestParseV2VmessLegacyJSON verifies vmess JSON with tls as string, port as
// string, scy cipher, and host used as both SNI and WS Host.
func TestParseV2VmessLegacyJSON(t *testing.T) {
	// JSON with "tls": "tls" (string), "port": "443" (string), "scy": "aes-128-gcm",
	// "host": "ws.example" used as SNI + WS Host header.
	jsonBody := []byte(`{"add":"8.8.8.8","port":"443","id":"uuid-123","net":"ws","tls":"tls","host":"ws.example","path":"/ray","scy":"aes-128-gcm"}`)
	enc := base64.StdEncoding.EncodeToString(jsonBody)
	body := []byte("vmess://" + enc + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "8.8.8.8", out[0].Host)
	assert.Equal(t, 443, out[0].Port, "string port must be parsed")
	assert.Equal(t, "uuid-123", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.True(t, out[0].Transport.TLS, `"tls":"tls" string must set TLS=true`)
	assert.Equal(t, "ws.example", out[0].Transport.SNI, "host must be used as SNI")
	assert.Equal(t, "/ray", out[0].Transport.WSPath)
	assert.Equal(t, "ws.example", out[0].Transport.WSHeaders["Host"], "host must be used as WS Host header")
	assert.Equal(t, "aes-128-gcm", out[0].Transport.Cipher, "scy must set cipher")
}

// TestParseV2VmessTLSBool verifies the "tls": true (bool) variant.
func TestParseV2VmessTLSBool(t *testing.T) {
	jsonBody := []byte(`{"add":"8.8.8.8","port":443,"id":"uuid","tls":true}`)
	enc := base64.StdEncoding.EncodeToString(jsonBody)
	body := []byte("vmess://" + enc + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.NotNil(t, out[0].Transport)
	assert.True(t, out[0].Transport.TLS)
}

// TestParseV2VmessTLSEmpty verifies "tls": "" means TLS off.
func TestParseV2VmessTLSEmpty(t *testing.T) {
	jsonBody := []byte(`{"add":"8.8.8.8","port":443,"id":"uuid","tls":""}`)
	enc := base64.StdEncoding.EncodeToString(jsonBody)
	body := []byte("vmess://" + enc + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.NotNil(t, out[0].Transport)
	assert.False(t, out[0].Transport.TLS)
}

// --- tuic token form (test #10) --------------------------------------------

// TestParseV2TuicTokenForm verifies tuic://token@host:port (no password) folds
// the token into Password and leaves Username empty.
func TestParseV2TuicTokenForm(t *testing.T) {
	body := []byte("tuic://mytoken@example.com:8443/?sni=real.example.com#node\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "mytoken", out[0].Password, "token form: Password holds the token")
	assert.Empty(t, out[0].Username, "token form: no password → Username empty")
	assert.Equal(t, model.SchemeTUIC, out[0].Scheme)
}

// --- ss URL-safe base64 userinfo (test #11) ---------------------------------

// TestParseV2SSURLSafeBase64 verifies SS userinfo encoded with URL-safe base64
// (RawURLEncoding / URLEncoding) decodes correctly.
func TestParseV2SSURLSafeBase64(t *testing.T) {
	// base64("aes-256-gcm:pass") in URL-safe encoding.
	raw := "aes-256-gcm:pass"
	urlSafe := base64.URLEncoding.EncodeToString([]byte(raw))
	body := []byte("ss://" + urlSafe + "@1.2.3.4:8388\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "pass", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "aes-256-gcm", out[0].Transport.Cipher)
}

// TestParseV2SSRawURLSafeBase64 verifies RawURLEncoding (no padding) decodes.
func TestParseV2SSRawURLSafeBase64(t *testing.T) {
	raw := "aes-256-gcm:pass"
	rawURLSafe := base64.RawURLEncoding.EncodeToString([]byte(raw))
	body := []byte("ss://" + rawURLSafe + "@1.2.3.4:8388\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "pass", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "aes-256-gcm", out[0].Transport.Cipher)
}

// --- empty / all-comment input (test #13) ----------------------------------

// TestParseV2Base64Empty verifies an empty body yields no proxies and no error.
func TestParseV2Base64Empty(t *testing.T) {
	out, err := ParseV2Base64([]byte(""), "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseV2Base64AllComments verifies a body of only comment/blank lines
// yields no proxies.
func TestParseV2Base64AllComments(t *testing.T) {
	body := []byte("# comment\n\n   \n# another\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// --- base64 decode failure → plaintext fallback (test #14) ------------------

// TestParseV2Base64MixedPlaintext verifies that when the body is NOT base64
// (plaintext URI lines), the parser falls back and parses the URIs.
func TestParseV2Base64MixedPlaintext(t *testing.T) {
	body := []byte("trojan://pw@1.1.1.1:443\nss://YWVzLTI1Ni1nY206cGFzcw==@2.2.2.2:8388\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	assert.Equal(t, model.SchemeSS, out[1].Scheme)
}

// --- clashyaml round-trip (test #8) -----------------------------------------

// TestClashYAMLRoundTripHy2 verifies a hy2 node parsed from clashyaml, re-emitted
// via Generate, and re-parsed retains all transport fields.
func TestClashYAMLRoundTripHy2(t *testing.T) {
	body := []byte(`
proxies:
  - name: hy2node
    type: hysteria2
    server: h2.example
    port: 443
    password: h2pw
    sni: real.example
    skip-cert-verify: true
    up: "100 Mbps"
    down: "200 Mbps"
    obfs: salamander
    obfs-password: obpw
    alpn: [h3]
`)
	raws, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, raws, 1)

	p := rawToProxy(raws[0])
	yaml, err := clash.Generate([]model.Proxy{p}, clash.Options{})
	require.NoError(t, err)

	reOut, err := ParseClashYAML(yaml, "clash")
	require.NoError(t, err)
	require.Len(t, reOut, 1)
	assert.Equal(t, model.SchemeHysteria2, reOut[0].Scheme)
	assert.Equal(t, "h2pw", reOut[0].Password)
	require.NotNil(t, reOut[0].Transport)
	assert.Equal(t, "real.example", reOut[0].Transport.SNI)
	assert.True(t, reOut[0].Transport.SkipCert)
	assert.Equal(t, "salamander", reOut[0].Transport.Obfs)
	assert.Equal(t, "obpw", reOut[0].Transport.ObfsPassword)
	assert.Equal(t, "100 Mbps", reOut[0].Transport.Up)
	assert.Equal(t, "200 Mbps", reOut[0].Transport.Down)
	assert.Equal(t, []string{"h3"}, reOut[0].Transport.ALPN)
}

// TestClashYAMLRoundTripAnyTLS verifies an anytls node round-trips through
// Generate → ParseClashYAML.
func TestClashYAMLRoundTripAnyTLS(t *testing.T) {
	body := []byte(`
proxies:
  - name: anytlsnode
    type: anytls
    server: atls.example
    port: 8443
    password: atpw
    sni: real.example
    client-id: cid1
    idle-sessions: 3
    alpn: [h2]
`)
	raws, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, raws, 1)

	p := rawToProxy(raws[0])
	yaml, err := clash.Generate([]model.Proxy{p}, clash.Options{})
	require.NoError(t, err)

	reOut, err := ParseClashYAML(yaml, "clash")
	require.NoError(t, err)
	require.Len(t, reOut, 1)
	assert.Equal(t, model.SchemeAnyTLS, reOut[0].Scheme)
	assert.Equal(t, "atpw", reOut[0].Password)
	require.NotNil(t, reOut[0].Transport)
	assert.Equal(t, "real.example", reOut[0].Transport.SNI)
	assert.Equal(t, "cid1", reOut[0].Transport.ClientID)
	assert.Equal(t, 3, reOut[0].Transport.IdleSessions)
	assert.Equal(t, []string{"h2"}, reOut[0].Transport.ALPN)
}

// TestClashYAMLRoundTripVless verifies a vless node round-trips.
func TestClashYAMLRoundTripVless(t *testing.T) {
	body := []byte(`
proxies:
  - name: vlessnode
    type: vless
    server: vless.example.com
    port: 443
    uuid: b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12
    network: tcp
    tls: true
    sni: real.example.com
    flow: xtls-rprx-vision
    client-fingerprint: chrome
    alpn: [h2, http/1.1]
`)
	raws, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, raws, 1)

	p := rawToProxy(raws[0])
	yaml, err := clash.Generate([]model.Proxy{p}, clash.Options{})
	require.NoError(t, err)

	reOut, err := ParseClashYAML(yaml, "clash")
	require.NoError(t, err)
	require.Len(t, reOut, 1)
	assert.Equal(t, model.SchemeVLESS, reOut[0].Scheme)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", reOut[0].Password)
	require.NotNil(t, reOut[0].Transport)
	assert.Equal(t, "tcp", reOut[0].Transport.Network)
	assert.True(t, reOut[0].Transport.TLS)
	assert.Equal(t, "real.example.com", reOut[0].Transport.SNI)
	assert.Equal(t, "xtls-rprx-vision", reOut[0].Transport.Flow)
	assert.Equal(t, "chrome", reOut[0].Transport.Fingerprint)
	assert.Equal(t, []string{"h2", "http/1.1"}, reOut[0].Transport.ALPN)
}

// TestClashYAMLRoundTripVlessReality verifies a reality vless node round-trips.
func TestClashYAMLRoundTripVlessReality(t *testing.T) {
	body := []byte(`
proxies:
  - name: vlessreal
    type: vless
    server: vless.example.com
    port: 443
    uuid: b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12
    network: tcp
    tls: true
    sni: r.example
    client-fingerprint: firefox
    reality-opts:
      public-key: BBBB
      short-id: ab12cd34
      spider-x: "/"
`)
	raws, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, raws, 1)

	p := rawToProxy(raws[0])
	yaml, err := clash.Generate([]model.Proxy{p}, clash.Options{})
	require.NoError(t, err)

	reOut, err := ParseClashYAML(yaml, "clash")
	require.NoError(t, err)
	require.Len(t, reOut, 1)
	require.NotNil(t, reOut[0].Transport)
	assert.Equal(t, "BBBB", reOut[0].Transport.PublicKey)
	assert.Equal(t, "ab12cd34", reOut[0].Transport.ShortID)
	assert.Equal(t, "/", reOut[0].Transport.SPX)
	assert.Equal(t, "firefox", reOut[0].Transport.Fingerprint)
}

// TestClashYAMLRoundTripTuic verifies a tuic node round-trips.
func TestClashYAMLRoundTripTuic(t *testing.T) {
	body := []byte(`
proxies:
  - name: tuicnode
    type: tuic
    server: tuic.example.com
    port: 8443
    uuid: b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12
    password: secretpass
    sni: real.example.com
    skip-cert-verify: true
    alpn: [h3]
`)
	raws, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, raws, 1)

	p := rawToProxy(raws[0])
	yaml, err := clash.Generate([]model.Proxy{p}, clash.Options{})
	require.NoError(t, err)

	reOut, err := ParseClashYAML(yaml, "clash")
	require.NoError(t, err)
	require.Len(t, reOut, 1)
	assert.Equal(t, model.SchemeTUIC, reOut[0].Scheme)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", reOut[0].Password)
	assert.Equal(t, "secretpass", reOut[0].Username)
	require.NotNil(t, reOut[0].Transport)
	assert.Equal(t, "real.example.com", reOut[0].Transport.SNI)
	assert.True(t, reOut[0].Transport.SkipCert)
	assert.Equal(t, []string{"h3"}, reOut[0].Transport.ALPN)
}

// --- helpers ----------------------------------------------------------------

// rawToProxy converts a RawProxy to a minimal alive model.Proxy for Generate.
func rawToProxy(rp model.RawProxy) model.Proxy {
	return model.Proxy{
		Host:      rp.Host,
		Port:      rp.Port,
		Scheme:    rp.Scheme,
		Password:  rp.Password,
		Username:  rp.Username,
		Raw:       rp.Raw,
		Alive:     true,
		Transport: rp.Transport,
	}
}

// --- V2Base64 Fetch with nil fetcher ----------------------------------------

// TestV2Base64FetchNilFetcher verifies a nil Fetcher returns an error.
func TestV2Base64FetchNilFetcher(t *testing.T) {
	s := &V2Base64{Name_: "v2", URL: "http://x"}
	_, err := s.Fetch(context.Background())
	assert.Error(t, err)
}

// TestClashYAMLFetchNilFetcher verifies a nil Fetcher returns an error.
func TestClashYAMLFetchNilFetcher(t *testing.T) {
	s := &ClashYAML{Name_: "clash", URL: "http://x"}
	_, err := s.Fetch(context.Background())
	assert.Error(t, err)
}

// TestParseV2Base64Base64Encoded verifies a standard-base64-encoded subscription
// body decodes and parses correctly.
func TestParseV2Base64Base64Encoded(t *testing.T) {
	lines := "trojan://pw@1.1.1.1:443\nss://YWVzLTI1Ni1nY206cGFzcw==@2.2.2.2:8388\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(lines))
	out, err := ParseV2Base64([]byte(encoded), "v2")
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	assert.Equal(t, model.SchemeSS, out[1].Scheme)
}

// TestParseV2Base64URLSafeEncoded verifies a URL-safe-base64-encoded body decodes.
func TestParseV2Base64URLSafeEncoded(t *testing.T) {
	lines := "trojan://pw@1.1.1.1:443\n"
	encoded := base64.URLEncoding.EncodeToString([]byte(lines))
	out, err := ParseV2Base64([]byte(encoded), "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
}

// TestParseV2SSPlainUserinfo verifies SS with plain (non-base64) userinfo.
func TestParseV2SSPlainUserinfo(t *testing.T) {
	body := []byte("ss://aes-256-gcm:pass@1.2.3.4:8388\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "pass", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "aes-256-gcm", out[0].Transport.Cipher)
}

// TestParseV2SSNoPort verifies SS without a port is rejected.
func TestParseV2SSNoPort(t *testing.T) {
	body := []byte("ss://YWVzLTI1Ni1nY206cGFzcw==@1.2.3.4\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out, "SS without port should be rejected")
}

// TestParseV2SSWithPlugin verifies SS with a SIP003 plugin query is captured.
// The plugin value uses the SIP003 convention "name;opt=val;opt=val".
func TestParseV2SSWithPlugin(t *testing.T) {
	// Build the query with url.Values so the plugin value is properly encoded.
	v := url.Values{}
	v.Set("plugin", "obfs-local;obfs=tls;obfs-host=example.com")
	body := []byte("ss://YWVzLTI1Ni1nY206cGFzcw==@1.2.3.4:8388?" + v.Encode() + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "obfs-local", out[0].Transport.Plugin)
	require.NotNil(t, out[0].Transport.PluginOpts)
	assert.Equal(t, "tls", out[0].Transport.PluginOpts["obfs"])
	assert.Equal(t, "example.com", out[0].Transport.PluginOpts["obfs-host"])
}

// TestParseV2VmessNoPort verifies vmess without a port is rejected.
func TestParseV2VmessNoPort(t *testing.T) {
	jsonBody := []byte(`{"add":"8.8.8.8","port":0,"id":"uuid"}`)
	enc := base64.StdEncoding.EncodeToString(jsonBody)
	body := []byte("vmess://" + enc + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseV2VmessBadJSON verifies vmess with invalid base64/JSON is skipped.
func TestParseV2VmessBadJSON(t *testing.T) {
	body := []byte("vmess://!!!notbase64!!!\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseV2Hy2DefaultPort verifies hy2 without a port defaults to 443.
func TestParseV2Hy2DefaultPort(t *testing.T) {
	body := []byte("hysteria2://pw@host.example/\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, 443, out[0].Port)
}

// TestParseV2AnyTLSDefaultPort verifies anytls without a port defaults to 443.
func TestParseV2AnyTLSDefaultPort(t *testing.T) {
	body := []byte("anytls://pw@host.example/\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, 443, out[0].Port)
}

// TestParseV2VlessDefaultPort verifies vless without a port defaults to 443.
func TestParseV2VlessDefaultPort(t *testing.T) {
	body := []byte("vless://uuid@host.example/\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, 443, out[0].Port)
}

// TestParseV2TuicDefaultPort verifies tuic without a port defaults to 443.
func TestParseV2TuicDefaultPort(t *testing.T) {
	body := []byte("tuic://uuid:pw@host.example/\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, 443, out[0].Port)
}

// TestParseV2UnknownScheme verifies an unknown scheme is skipped.
func TestParseV2UnknownScheme(t *testing.T) {
	body := []byte("unknown://stuff@1.2.3.4:80\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseV2SSMissingAt verifies SS without an @ is rejected.
func TestParseV2SSMissingAt(t *testing.T) {
	body := []byte("ss://YWVzLTI1Ni1nY206cGFzcw==\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseV2TrojanEmptyHost verifies a trojan with empty host is rejected.
func TestParseV2TrojanEmptyHost(t *testing.T) {
	body := []byte("trojan://pw@/443\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseV2Base64WhitespaceOnly verifies whitespace-only body yields nothing.
func TestParseV2Base64WhitespaceOnly(t *testing.T) {
	body := []byte("   \n\t\n  \n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseV2Base64MultipleLines verifies multiple URIs in one body parse.
func TestParseV2Base64MultipleLines(t *testing.T) {
	body := []byte(strings.Join([]string{
		"trojan://pw1@1.1.1.1:443",
		"trojan://pw2@2.2.2.2:443",
		"ss://YWVzLTI1Ni1nY206cGFzcw==@3.3.3.3:8388",
	}, "\n"))
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 3)
}

// --- M3 fix: Raw = #fragment (node name), not the whole URI ------------------

// TestParseV2FragmentBecomesRaw verifies the M3 fix: every v2ray share-link
// parser sets Raw to the #fragment (URL-decoded node name), NOT the entire URI.
// Before the fix, Raw=uri which made the Clash YAML emit the full URI as the
// node name — unreadable in any subscription client.
func TestParseV2FragmentBecomesRaw(t *testing.T) {
	// trojan with a #fragment carrying a space (percent-encoded as %20).
	body := []byte("trojan://secret@1.1.1.1:443#HK%20Trojan\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "HK Trojan", out[0].Raw, "trojan Raw must be the URL-decoded #fragment (M3 fix)")
	assert.NotContains(t, out[0].Raw, "trojan://", "Raw must not contain the URI scheme (M3 fix)")

	// ss with a #fragment.
	body = []byte("ss://YWVzLTI1Ni1nY206cGFzcw==@2.2.2.2:8388#US-SS\n")
	out, err = ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "US-SS", out[0].Raw, "ss Raw must be the #fragment (M3 fix)")

	// hy2 with a #fragment.
	body = []byte("hy2://pw@3.3.3.3:443?sni=real.example#JP-Hy2\n")
	out, err = ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "JP-Hy2", out[0].Raw, "hy2 Raw must be the #fragment (M3 fix)")

	// vless with a #fragment.
	body = []byte("vless://uuid@4.4.4.4:443?type=tcp&security=tls&sni=real.example#DE-Vless\n")
	out, err = ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "DE-Vless", out[0].Raw, "vless Raw must be the #fragment (M3 fix)")

	// tuic with a #fragment.
	body = []byte("tuic://uuid:pw@5.5.5.5:443?sni=real.example#SG-Tuic\n")
	out, err = ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "SG-Tuic", out[0].Raw, "tuic Raw must be the #fragment (M3 fix)")

	// anytls with a #fragment.
	body = []byte("anytls://pw@6.6.6.6:443?sni=real.example#UK-AnyTLS\n")
	out, err = ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "UK-AnyTLS", out[0].Raw, "anytls Raw must be the #fragment (M3 fix)")
}

// TestParseV2FallbackNameWhenNoFragment verifies a v2ray share-link without a
// #fragment falls back to "scheme-host:port" so the node is never anonymous in
// subscription output.
func TestParseV2FallbackNameWhenNoFragment(t *testing.T) {
	body := []byte("trojan://secret@1.1.1.1:443\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "trojan-1.1.1.1:443", out[0].Raw, "no fragment → scheme-host:port fallback")

	body = []byte("ss://YWVzLTI1Ni1nY206cGFzcw==@2.2.2.2:8388\n")
	out, err = ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	// ss uses fragmentFromURI which returns "" when no fragment — the node is
	// anonymous (Raw=""), matching clashyaml's behaviour for a nameless node.
	assert.Empty(t, out[0].Raw, "ss without fragment → empty Raw (anonymous)")
}

// TestParseV2VmessPSBecomesRaw verifies vmess JSON "ps" field becomes Raw (M3
// fix), with a fallback to "vmess-host:port" when ps is absent.
func TestParseV2VmessPSBecomesRaw(t *testing.T) {
	// vmess JSON with a "ps" name.
	jsonBody := []byte(`{"add":"1.1.1.1","port":443,"id":"uuid","ps":"HK-VMess"}`)
	enc := base64.StdEncoding.EncodeToString(jsonBody)
	body := []byte("vmess://" + enc + "\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "HK-VMess", out[0].Raw, "vmess Raw must be the JSON ps field (M3 fix)")
	assert.NotContains(t, out[0].Raw, "vmess://", "Raw must not contain the URI scheme")

	// vmess JSON without a "ps" → fallback name.
	jsonBody = []byte(`{"add":"2.2.2.2","port":8443,"id":"uuid"}`)
	enc = base64.StdEncoding.EncodeToString(jsonBody)
	body = []byte("vmess://" + enc + "\n")
	out, err = ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "vmess-2.2.2.2:8443", out[0].Raw, "no ps → vmess-host:port fallback")
}

// TestFragmentFromURI verifies the fragment extractor handles edge cases:
// no fragment, percent-decoding, and a fragment that contains a "?" (unusual but
// guarded against).
func TestFragmentFromURI(t *testing.T) {
	assert.Equal(t, "", fragmentFromURI("trojan://pw@host:443"), "no fragment → empty")
	assert.Equal(t, "HK Node", fragmentFromURI("trojan://pw@host:443#HK%20Node"), "percent-decoded")
	assert.Equal(t, "name", fragmentFromURI("trojan://pw@host:443?x=1#name"), "fragment after query")
	// A "?" inside a fragment (unusual) is treated as the end of the fragment.
	assert.Equal(t, "pre", fragmentFromURI("trojan://pw@host:443#pre?post"), "fragment ends at ?")
}

// TestFallbackName verifies the fallback name builder produces the documented
// "scheme-host:port" form.
func TestFallbackName(t *testing.T) {
	assert.Equal(t, "trojan-1.2.3.4:443", fallbackName(model.SchemeTrojan, "1.2.3.4", 443))
	assert.Equal(t, "vmess-[::1]:8443", fallbackName(model.SchemeVMess, "[::1]", 8443))
}

// TestNameOrFallback verifies the wrapper prefers the fragment and falls back.
func TestNameOrFallback(t *testing.T) {
	assert.Equal(t, "HK", nameOrFallback("HK", model.SchemeTrojan, "1.1.1.1", 443), "fragment wins when non-empty")
	assert.Equal(t, "trojan-1.1.1.1:443", nameOrFallback("", model.SchemeTrojan, "1.1.1.1", 443), "fallback when fragment empty")
}

// --- SubscriptionFetcher / ParseSubscription / FetchSubscription ------------

// TestParseSubscriptionAutoDetectClashYAML verifies a Clash YAML body is
// detected by the "proxies:" line prefix and routed to ParseClashYAML.
func TestParseSubscriptionAutoDetectClashYAML(t *testing.T) {
	body := []byte(`
proxies:
  - name: ss1
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: pass
`)
	out, err := ParseSubscription(body, "sub")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeSS, out[0].Scheme)
	assert.Equal(t, "ss1", out[0].Raw, "Clash YAML Raw = name field")
}

// TestParseSubscriptionAutoDetectV2Base64 verifies a v2ray-base64 body (base64
// of URI lines) is routed to ParseV2Base64.
func TestParseSubscriptionAutoDetectV2Base64(t *testing.T) {
	// base64("trojan://secret@1.1.1.1:443#HK\n")
	enc := base64.StdEncoding.EncodeToString([]byte("trojan://secret@1.1.1.1:443#HK\n"))
	out, err := ParseSubscription([]byte(enc), "sub")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	assert.Equal(t, "HK", out[0].Raw, "v2base64 Raw = #fragment (M3 fix)")
}

// TestParseSubscriptionPlaintextURIs verifies a plaintext URI-list body (no
// base64, no "proxies:") falls through to ParseV2Base64's plaintext fallback.
func TestParseSubscriptionPlaintextURIs(t *testing.T) {
	body := []byte("trojan://secret@1.1.1.1:443#HK\nss://YWVzLTI1Ni1nY206cGFzcw==@2.2.2.2:8388#US\n")
	out, err := ParseSubscription(body, "sub")
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, "HK", out[0].Raw)
	assert.Equal(t, "US", out[1].Raw)
}

// TestLooksLikeClashYAML verifies the heuristic: a "proxies:" line at the start
// (after optional leading whitespace) within the first 4 KiB is detected.
func TestLooksLikeClashYAML(t *testing.T) {
	assert.True(t, looksLikeClashYAML([]byte("proxies:\n  - name: x\n")), "top-level proxies:")
	assert.True(t, looksLikeClashYAML([]byte("\n\nproxies: []\n")), "proxies after blanks")
	assert.True(t, looksLikeClashYAML([]byte("  proxies:\n    - x\n")), "indented proxies:")
	assert.False(t, looksLikeClashYAML([]byte("trojan://pw@host:443\n")), "v2ray URI → not clash YAML")
	assert.False(t, looksLikeClashYAML([]byte("foo: bar\n")), "non-proxies YAML → not detected")
	// A "proxies:" key buried past 4 KiB is NOT detected (documented limitation).
	big := make([]byte, 5000)
	for i := range big {
		big[i] = '\n'
	}
	big = append(big, []byte("proxies:\n  - name: x\n")...)
	assert.False(t, looksLikeClashYAML(big), "proxies past 4 KiB → not detected (documented limitation)")
}

// TestHasLinePrefix verifies the no-allocation line scanner.
func TestHasLinePrefix(t *testing.T) {
	assert.True(t, hasLinePrefix([]byte("proxies:\n"), "proxies:"))
	assert.True(t, hasLinePrefix([]byte("  proxies:\n"), "proxies:"))
	assert.True(t, hasLinePrefix([]byte("foo: bar\nproxies: []\n"), "proxies:"))
	assert.False(t, hasLinePrefix([]byte("foo: bar\n"), "proxies:"))
	assert.False(t, hasLinePrefix([]byte(""), "proxies:"))
	assert.False(t, hasLinePrefix([]byte("proxies-group: x\n"), "proxies:"), "prefix must match a line start, not a substring")
}

// TestSubscriptionFetcherSizeCap verifies a body over the 10 MiB cap is rejected
// rather than silently truncated.
func TestSubscriptionFetcherSizeCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Write maxSubscriptionBytes + 1 of zeros. The fetcher must reject.
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write(make([]byte, maxSubscriptionBytes+1))
	}))
	defer srv.Close()

	f := &SubscriptionFetcher{Client: srv.Client(), Timeout: 10 * time.Second}
	_, err := f.Fetch(context.Background(), srv.URL)
	require.Error(t, err, "body over the 10 MiB cap must be rejected")
	assert.Contains(t, err.Error(), "exceeds")
}

// TestSubscriptionFetcherHappyPath verifies a small body is fetched unchanged.
func TestSubscriptionFetcherHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("trojan://secret@1.1.1.1:443#HK\n"))
	}))
	defer srv.Close()

	f := &SubscriptionFetcher{Client: srv.Client(), Timeout: 10 * time.Second}
	body, err := f.Fetch(context.Background(), srv.URL)
	require.NoError(t, err)
	assert.Contains(t, string(body), "trojan://")
}

// TestSubscriptionFetcherRejects4xx verifies a non-2xx status is an error.
func TestSubscriptionFetcherRejects4xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	f := &SubscriptionFetcher{Client: srv.Client(), Timeout: 10 * time.Second}
	_, err := f.Fetch(context.Background(), srv.URL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "404")
}

// TestSubscriptionFetcherUserAgent verifies the configured User-Agent is sent.
func TestSubscriptionFetcherUserAgent(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("trojan://secret@1.1.1.1:443#HK\n"))
	}))
	defer srv.Close()

	f := &SubscriptionFetcher{Client: srv.Client(), UserAgent: "clash-verge/v2", Timeout: 10 * time.Second}
	_, err := f.Fetch(context.Background(), srv.URL)
	require.NoError(t, err)
	assert.Equal(t, "clash-verge/v2", gotUA, "configured User-Agent must be sent")
}

// TestFetchSubscriptionEndToEnd verifies the convenience wrapper fetches +
// parses a v2ray-base64 body into RawProxy nodes.
func TestFetchSubscriptionEndToEnd(t *testing.T) {
	enc := base64.StdEncoding.EncodeToString([]byte("trojan://secret@1.1.1.1:443#HK\nss://YWVzLTI1Ni1nY206cGFzcw==@2.2.2.2:8388#US\n"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte(enc))
	}))
	defer srv.Close()

	f := &SubscriptionFetcher{Client: srv.Client(), Timeout: 10 * time.Second}
	out, err := FetchSubscription(context.Background(), f, srv.URL)
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, "HK", out[0].Raw, "M3 fix: Raw = #fragment")
	assert.Equal(t, "US", out[1].Raw, "M3 fix: Raw = #fragment")
}

// TestParseClashYAMLEmpty verifies an empty clash YAML yields no proxies.
func TestParseClashYAMLEmpty(t *testing.T) {
	out, err := ParseClashYAML([]byte("proxies: []\n"), "clash")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseClashYAMLNoProxiesKey verifies a YAML without a proxies key yields nothing.
func TestParseClashYAMLNoProxiesKey(t *testing.T) {
	out, err := ParseClashYAML([]byte("foo: bar\n"), "clash")
	require.NoError(t, err)
	assert.Empty(t, out)
}

// TestParseClashYAMLTrojan verifies trojan parsing from clash YAML. Trojan now
// carries a Transport (sni/skip-cert-verify/alpn + optional network/ws-opts/grpc-opts)
// so the Clash builder can re-emit the transport faithfully.
func TestParseClashYAMLTrojan(t *testing.T) {
	body := []byte(`
proxies:
  - name: tjnode
    type: trojan
    server: tj.example
    port: 443
    password: tjpass
    sni: real.example
    skip-cert-verify: true
    alpn: [h2]
`)
	out, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	assert.Equal(t, "tjpass", out[0].Password)
	require.NotNil(t, out[0].Transport, "trojan must carry a Transport for sni/skip-cert/alpn")
	assert.Equal(t, "real.example", out[0].Transport.SNI)
	assert.True(t, out[0].Transport.SkipCert)
	assert.Equal(t, []string{"h2"}, out[0].Transport.ALPN)
}

// TestParseClashYAMLVlessWithWS verifies vless with ws-opts is parsed.
func TestParseClashYAMLVlessWithWS(t *testing.T) {
	body := []byte(`
proxies:
  - name: vlessws
    type: vless
    server: vless.example.com
    port: 443
    uuid: b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12
    network: ws
    tls: true
    sni: real.example.com
    ws-opts:
      path: /ray
      headers:
        Host: ws.example
`)
	out, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "ws", out[0].Transport.Network)
	assert.Equal(t, "/ray", out[0].Transport.WSPath)
	assert.Equal(t, "ws.example", out[0].Transport.WSHeaders["Host"])
}

// TestParseClashYAMLTrojanWS verifies trojan with ws-opts and network is parsed
// into the Transport so the Clash builder can re-emit it.
func TestParseClashYAMLTrojanWS(t *testing.T) {
	body := []byte(`
proxies:
  - name: tjws
    type: trojan
    server: tj.example
    port: 443
    password: tjpass
    network: ws
    sni: real.example
    skip-cert-verify: true
    alpn: [h2]
    ws-opts:
      path: /ray
      headers:
        Host: ws.example
`)
	out, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "ws", out[0].Transport.Network)
	assert.Equal(t, "real.example", out[0].Transport.SNI)
	assert.True(t, out[0].Transport.SkipCert)
	assert.Equal(t, []string{"h2"}, out[0].Transport.ALPN)
	assert.Equal(t, "/ray", out[0].Transport.WSPath)
	assert.Equal(t, "ws.example", out[0].Transport.WSHeaders["Host"])
}

// TestClashYAMLRoundTripTrojan verifies a trojan node with transport metadata
// round-trips through Generate → ParseClashYAML with sni/alpn/skip-cert intact.
func TestClashYAMLRoundTripTrojan(t *testing.T) {
	body := []byte(`
proxies:
  - name: tjnode
    type: trojan
    server: tj.example
    port: 443
    password: tjpass
    sni: real.example
    skip-cert-verify: true
    alpn: [h2]
`)
	raws, err := ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, raws, 1)

	p := rawToProxy(raws[0])
	yaml, err := clash.Generate([]model.Proxy{p}, clash.Options{})
	require.NoError(t, err)

	reOut, err := ParseClashYAML(yaml, "clash")
	require.NoError(t, err)
	require.Len(t, reOut, 1)
	assert.Equal(t, model.SchemeTrojan, reOut[0].Scheme)
	assert.Equal(t, "tjpass", reOut[0].Password)
	require.NotNil(t, reOut[0].Transport)
	assert.Equal(t, "real.example", reOut[0].Transport.SNI)
	assert.True(t, reOut[0].Transport.SkipCert)
	assert.Equal(t, []string{"h2"}, reOut[0].Transport.ALPN)
}

// TestParseV2TrojanWithTransport verifies a trojan URI with query params
// (sni/insecure/alpn/type/path/host) populates the Transport.
func TestParseV2TrojanWithTransport(t *testing.T) {
	body := []byte("trojan://secret@example.com:443/?sni=real.example&allowInsecure=1&alpn=h2&type=ws&path=/ray&host=ws.example#node\n")
	out, err := ParseV2Base64(body, "v2")
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, model.SchemeTrojan, out[0].Scheme)
	assert.Equal(t, "secret", out[0].Password)
	require.NotNil(t, out[0].Transport)
	assert.Equal(t, "real.example", out[0].Transport.SNI)
	assert.True(t, out[0].Transport.SkipCert)
	assert.Equal(t, []string{"h2"}, out[0].Transport.ALPN)
	assert.Equal(t, "ws", out[0].Transport.Network)
	assert.Equal(t, "/ray", out[0].Transport.WSPath)
	assert.Equal(t, "ws.example", out[0].Transport.WSHeaders["Host"])
}
