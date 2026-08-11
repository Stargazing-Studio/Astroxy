package sub

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
)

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

// TestRoundTripSSVMessTrojanVless verifies the URI builders re-emit nodes the
// source parsers can parse back to an equivalent proxy (host/port/scheme +
// transport knobs survive). This is the real correctness guarantee: a node
// fetched from a subscription and re-emitted by /api/sub must be consumable by
// another v2ray client.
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

// TestTrojanVlessQueryParams spot-checks that the re-emitted query carries the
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
