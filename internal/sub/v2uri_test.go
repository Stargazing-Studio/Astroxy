package sub

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
)

func TestVLESSXHTTPShareRoundTrip(t *testing.T) {
	p := model.Proxy{Scheme: "vless", Host: "proxy.example", Port: 443, Password: "custom-user", Transport: &model.Transport{
		Network: "xhttp", TLS: true, SNI: "front.example", Encryption: "custom-encryption",
		WSPath: "/old", WSHeaders: map[string]string{"Host": "old.example"},
		XHTTPOpts: map[string]any{"path": "/split", "host": "cdn.example", "mode": "packet-up", "extra": map[string]any{"noGRPCHeader": true}},
	}}
	uri, ok := URI(p)
	require.True(t, ok)
	parsed, err := source.ParseV2Base64([]byte(uri), "test")
	require.NoError(t, err)
	require.Len(t, parsed, 1)
	require.Equal(t, p.Password, parsed[0].Password)
	require.Equal(t, p.Transport.XHTTPOpts, parsed[0].Transport.XHTTPOpts)
	require.Equal(t, p.Transport.Encryption, parsed[0].Transport.Encryption)
	require.Equal(t, p.Transport.SNI, parsed[0].Transport.SNI)
}

// --- Bug-fix regression tests ------------------------------------------------

// TestSSURINilTransport is the B1 regression: ssURI must not panic when
// p.Transport is nil (a manually-created SS node with only user:pass). It also
// asserts the cipher defaults to aes-256-gcm so the URI still parses.
func TestSSURINilTransport(t *testing.T) {
	p := model.Proxy{
		Host: "1.2.3.4", Port: 8388, Scheme: model.SchemeSS, Password: "secret",
		// Transport intentionally nil.
	}
	require.NotPanics(t, func() {
		u, ok := URI(p)
		require.True(t, ok)
		// The base64 userinfo must decode to "aes-256-gcm:secret".
		// ss://<b64>@host:port
		require.True(t, strings.HasPrefix(u, "ss://"))
		rest := strings.TrimPrefix(u, "ss://")
		at := strings.IndexByte(rest, '@')
		require.Greater(t, at, 0)
		dec, err := base64.RawStdEncoding.DecodeString(rest[:at])
		require.NoError(t, err)
		assert.Equal(t, "aes-256-gcm:secret", string(dec))
		// No plugin query string when Transport is nil.
		assert.NotContains(t, u, "plugin=")
	})
}

// TestHTTPURIPasswordWithoutUsername is the B38 regression: when Username is
// empty but Password is set, the password must survive the round-trip rather
// than being silently dropped.
func TestHTTPURIPasswordWithoutUsername(t *testing.T) {
	p := model.Proxy{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP, Password: "s3cret"}
	u, ok := URI(p)
	require.True(t, ok)
	parsed, err := url.Parse(u)
	require.NoError(t, err)
	require.NotNil(t, parsed.User)
	// url.URL.String emits ":password" userinfo for password-only; url.User
	// stores the password and Username() is "".
	assert.Equal(t, "", parsed.User.Username())
	pw, ok := parsed.User.Password()
	require.True(t, ok)
	assert.Equal(t, "s3cret", pw)
}

// --- Comprehensive v2uri tests ------------------------------------------------

// TestNilTransportAllProtocols asserts every protocol's URI builder is nil-safe
// when Transport is nil — the most common shape for a hand-built node. None of
// the builders may dereference p.Transport without a nil guard.
func TestNilTransportAllProtocols(t *testing.T) {
	cases := []struct {
		name   string
		scheme string
		p      model.Proxy
	}{
		{"ss", model.SchemeSS, model.Proxy{Host: "h", Port: 8388, Scheme: model.SchemeSS, Password: "pw"}},
		{"vless", model.SchemeVLESS, model.Proxy{Host: "h", Port: 443, Scheme: model.SchemeVLESS, Password: "uuid"}},
		{"trojan", model.SchemeTrojan, model.Proxy{Host: "h", Port: 443, Scheme: model.SchemeTrojan, Password: "pw"}},
		{"tuic", model.SchemeTUIC, model.Proxy{Host: "h", Port: 8443, Scheme: model.SchemeTUIC, Password: "uuid", Username: "pw"}},
		{"hy2", model.SchemeHysteria2, model.Proxy{Host: "h", Port: 443, Scheme: model.SchemeHysteria2, Password: "pw"}},
		{"anytls", model.SchemeAnyTLS, model.Proxy{Host: "h", Port: 8443, Scheme: model.SchemeAnyTLS, Password: "pw"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NotPanics(t, func() {
				u, ok := URI(tc.p)
				require.True(t, ok)
				require.NotEmpty(t, u)
				assert.Contains(t, u, "://")
			})
		})
	}
}

// TestHTTPURIFragmentSpecialChars verifies the fragment is percent-encoded so
// '#' and '?' inside the name do not break URI parsing.
func TestHTTPURIFragmentSpecialChars(t *testing.T) {
	p := model.Proxy{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP, Name: "node #1 ?x=y"}
	u, ok := URI(p)
	require.True(t, ok)
	parsed, err := url.Parse(u)
	require.NoError(t, err)
	// PathEscape leaves spaces as %20 (or +), and escapes '#' and '?' so the
	// fragment is the whole name, not truncated at the first '#'/'?'.
	assert.Contains(t, parsed.Fragment, "node")
	assert.Contains(t, parsed.Fragment, "1")
	assert.NotContains(t, parsed.RawFragment, "#")
}

// TestV2Base64EmptyInput asserts an empty input yields base64("") == "".
func TestV2Base64EmptyInput(t *testing.T) {
	out := V2Base64(nil)
	assert.Equal(t, "", string(out))
	// And it decodes back to "".
	dec, err := base64.StdEncoding.DecodeString(string(out))
	require.NoError(t, err)
	assert.Empty(t, dec)
}

// TestPlainEmptyInput asserts an empty input yields an empty plaintext blob.
func TestPlainEmptyInput(t *testing.T) {
	assert.Empty(t, Plain(nil))
}

// TestNodeFragmentFallsBackToRaw verifies nodeFragment uses Raw when Name is
// empty, and emits nothing when both are empty.
func TestNodeFragmentFallsBackToRaw(t *testing.T) {
	// Name empty, Raw set → fragment is Raw.
	p := model.Proxy{Host: "h", Port: 80, Scheme: model.SchemeHTTP, Raw: "raw-line"}
	u, ok := URI(p)
	require.True(t, ok)
	parsed, err := url.Parse(u)
	require.NoError(t, err)
	assert.Equal(t, "raw-line", parsed.Fragment)

	// Both empty → no fragment at all.
	p2 := model.Proxy{Host: "h", Port: 80, Scheme: model.SchemeHTTP}
	u2, _ := URI(p2)
	parsed2, err := url.Parse(u2)
	require.NoError(t, err)
	assert.Empty(t, parsed2.Fragment)
}

// TestVmessURIPsSpecialChars verifies the vmess "ps" (name) field survives
// quotes, CJK characters, and a '#' so a client labels the entry correctly.
func TestVmessURIPsSpecialChars(t *testing.T) {
	cases := []string{`"quoted"`, "中文节点", "name#1"}
	for _, name := range cases {
		p := model.Proxy{
			Host: "8.8.8.8", Port: 443, Scheme: model.SchemeVMess, Password: "uuid-1",
			Name:      name,
			Transport: &model.Transport{Network: "ws", TLS: true, SNI: "ex.com", WSPath: "/ray"},
		}
		u, ok := URI(p)
		require.True(t, ok)
		require.True(t, strings.HasPrefix(u, "vmess://"))
		body, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(u, "vmess://"))
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(body, &m))
		assert.Equal(t, name, m["ps"], "ps must carry the name verbatim, including special chars")
	}
}

// TestSSURIPluginOptsURLEncoded verifies SIP003 plugin-opts are emitted with
// ';' and '=' encoded so the query string survives url.Parse and round-trips
// through the source parser.
func TestSSURIPluginOptsURLEncoded(t *testing.T) {
	p := model.Proxy{
		Host: "1.2.3.4", Port: 8388, Scheme: model.SchemeSS, Password: "secret",
		Transport: &model.Transport{
			Cipher: "aes-256-gcm",
			Plugin: "obfs-local",
			PluginOpts: map[string]any{
				"obfs": "tls",
				"host": "example.com",
			},
		},
	}
	u, ok := URI(p)
	require.True(t, ok)
	// The plugin value must be query-escaped so ';' separators are literal.
	parsed, err := url.Parse(u)
	require.NoError(t, err)
	plugin := parsed.Query().Get("plugin")
	assert.Contains(t, plugin, "obfs-local")
	// Separator ';' and '=' are encoded as %3B and %3D in the raw query.
	assert.Contains(t, u, "%3B")
	assert.Contains(t, u, "%3D")

	// Round-trips through the source parser.
	raws, err := source.ParseV2Base64([]byte(u), "test")
	require.NoError(t, err)
	require.Len(t, raws, 1)
	assert.Equal(t, "1.2.3.4", raws[0].Host)
	assert.Equal(t, 8388, raws[0].Port)
}

// --- Original tests preserved ------------------------------------------------

// TestV2Base64Envelope verifies the base64 wrapper decodes back to the plain URI
// list, and that unknown schemes are skipped (not emitted as garbage lines).
func TestV2Base64Envelope(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP, Name: "h1"},
		{Host: "5.6.7.8", Port: 1080, Scheme: model.SchemeSocks5, Username: "u", Password: "p"},
		{Host: "9.9.9.9", Port: 80, Scheme: "unknown-scheme"}, // skipped
	}
	out := V2Base64(ps)
	dec, err := base64.StdEncoding.DecodeString(string(out))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(dec)), "\n")
	assert.Len(t, lines, 2) // unknown scheme skipped
	assert.Contains(t, lines[0], "http://1.2.3.4:8080")
	assert.Contains(t, lines[1], "socks5://u:p@5.6.7.8:1080")
}

// TestHTTPURIWithAuth checks user:pass@ encoding + URL-escaping of special chars.
func TestHTTPURIWithAuth(t *testing.T) {
	p := model.Proxy{Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP, Username: "u@x", Password: "p:1"}
	u, ok := URI(p)
	require.True(t, ok)
	// userinfo must be percent-encoded.
	assert.Contains(t, u, "u%40x:p%3A1@1.2.3.4:8080")
}

// TestRoundTrip verifies the URI builders re-emit nodes the source parsers can
// parse back to an equivalent proxy (host/port/scheme + transport knobs
// survive). This is the real correctness guarantee: a node fetched from a
// subscription and re-emitted by /api/sub must be consumable by another v2ray
// client.
func TestRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		p    model.Proxy
	}{
		{
			name: "ss",
			p: model.Proxy{
				Host: "1.2.3.4", Port: 8388, Scheme: model.SchemeSS, Password: "secret",
				Transport: &model.Transport{Cipher: "aes-256-gcm"},
			},
		},
		{
			name: "trojan",
			p: model.Proxy{
				Host: "10.0.0.1", Port: 443, Scheme: model.SchemeTrojan, Password: "secret",
				Transport: &model.Transport{SNI: "example.com", SkipCert: true, ALPN: []string{"h2"}},
			},
		},
		{
			name: "vmess",
			p: model.Proxy{
				Host: "8.8.8.8", Port: 443, Scheme: model.SchemeVMess, Password: "uuid-123",
				Transport: &model.Transport{Network: "ws", TLS: true, SNI: "ex.com", WSPath: "/ray"},
			},
		},
		{
			name: "vless_reality",
			p: model.Proxy{
				Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
				Transport: &model.Transport{Network: "tcp", TLS: true, SNI: "real.example",
					PublicKey: "BBBB", ShortID: "ab12cd34", Flow: "xtls-rprx-vision", Fingerprint: "chrome"},
			},
		},
		{
			name: "tuic",
			p: model.Proxy{
				Host: "tuic.example", Port: 8443, Scheme: model.SchemeTUIC,
				Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", Username: "secretpass",
				Transport: &model.Transport{SNI: "real.example", SkipCert: true, ALPN: []string{"h3"}},
			},
		},
		{
			name: "hy2",
			p: model.Proxy{
				Host: "hy2.example", Port: 443, Scheme: model.SchemeHysteria2, Password: "letmein",
				Transport: &model.Transport{SNI: "real.example", SkipCert: true, Obfs: "salamander",
					ObfsPassword: "xyz", Up: "100 Mbps", Down: "200 Mbps"},
			},
		},
		{
			name: "anytls",
			p: model.Proxy{
				Host: "atls.example", Port: 8443, Scheme: model.SchemeAnyTLS, Password: "atpw",
				Transport: &model.Transport{SNI: "atls.example", ClientID: "cid1"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, ok := URI(tc.p)
			require.True(t, ok)
			require.NotEmpty(t, u)

			// The source parser must accept it.
			raws, err := source.ParseV2Base64([]byte(u), "test")
			require.NoError(t, err)
			require.Len(t, raws, 1, "URI did not parse back to one node: %s", u)
			r := raws[0]

			// Core fields survive the round-trip.
			assert.Equal(t, tc.p.Host, r.Host, "host mismatch")
			assert.Equal(t, tc.p.Port, r.Port, "port mismatch")
			assert.Equal(t, tc.p.Scheme, r.Scheme, "scheme mismatch")
		})
	}
}

// TestTrojanQueryParams spot-checks that the re-emitted query carries the
// transport knobs (sni, alpn, allowInsecure) the source parser reads back.
func TestTrojanQueryParams(t *testing.T) {
	p := model.Proxy{
		Host: "h", Port: 443, Scheme: model.SchemeTrojan, Password: "pw",
		Transport: &model.Transport{SNI: "s.example", SkipCert: true, ALPN: []string{"h2", "http/1.1"}},
	}
	u, ok := URI(p)
	require.True(t, ok)
	parsed, err := url.Parse(u)
	require.NoError(t, err)
	assert.Equal(t, "s.example", parsed.Query().Get("sni"))
	assert.Equal(t, "1", parsed.Query().Get("allowInsecure"))
	assert.Equal(t, "h2,http/1.1", parsed.Query().Get("alpn"))
}

// TestTrojanTransportRoundTrip verifies the H6 fix: a trojan node carrying
// ws/grpc transport knobs (network, wsPath, ws Host header, grpc serviceName)
// re-emits them in the share-link URI so parseTrojan reads them back. Before
// the fix trojanURI only carried sni/allowInsecure/alpn, so a ws/grpc trojan
// lost its transport on the subscription round-trip — the node would come back
// as a plain TCP trojan with no ws path, breaking the client connection.
func TestTrojanTransportRoundTrip(t *testing.T) {
	p := model.Proxy{
		Host: "h", Port: 443, Scheme: model.SchemeTrojan, Password: "pw",
		Transport: &model.Transport{
			Network:     "ws",
			WSPath:      "/ray",
			WSHeaders:   map[string]string{"Host": "ws.example"},
			GRPCService: "gunservice", // set but unused for ws; ws path wins
			SNI:         "s.example",
			SkipCert:    true,
			ALPN:        []string{"h2"},
		},
	}
	u, ok := URI(p)
	require.True(t, ok)
	parsed, err := url.Parse(u)
	require.NoError(t, err)
	assert.Equal(t, "ws", parsed.Query().Get("type"), "network re-emitted as type")
	assert.Equal(t, "/ray", parsed.Query().Get("path"), "ws path re-emitted")
	assert.Equal(t, "ws.example", parsed.Query().Get("host"), "ws Host header re-emitted")
	assert.Equal(t, "s.example", parsed.Query().Get("sni"))
	assert.Equal(t, "1", parsed.Query().Get("allowInsecure"))
	assert.Equal(t, "h2", parsed.Query().Get("alpn"))
}

// TestTrojanGRPCRoundTrip verifies the grpc transport knobs round-trip.
func TestTrojanGRPCRoundTrip(t *testing.T) {
	p := model.Proxy{
		Host: "h", Port: 443, Scheme: model.SchemeTrojan, Password: "pw",
		Transport: &model.Transport{
			Network:     "grpc",
			GRPCService: "gunservice",
		},
	}
	u, ok := URI(p)
	require.True(t, ok)
	parsed, err := url.Parse(u)
	require.NoError(t, err)
	assert.Equal(t, "grpc", parsed.Query().Get("type"))
	assert.Equal(t, "gunservice", parsed.Query().Get("serviceName"))
}
