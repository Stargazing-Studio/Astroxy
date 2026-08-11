package source

import (
	"context"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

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

// TestParseClashYAMLTrojan verifies trojan parsing from clash YAML. Trojan does
// not carry a Transport in the source parser (it has no transport metadata beyond
// the base TLS fields, which the Clash builder reconstructs from Host/sni).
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
	// Trojan has no Transport in the source parser.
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
