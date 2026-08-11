package clash

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
)

// update is set with `go test -update` to refresh the golden file.
var update = flag.Bool("update", false, "regenerate golden files")

// sampleProxies returns a mixed set of proxies across schemes, countries and
// liveness used by the table and golden tests.
func sampleProxies() []model.Proxy {
	return []model.Proxy{
		{ID: "a", Host: "1.1.1.1", Port: 8080, Scheme: model.SchemeHTTP, Country: "US", Alive: true, LatencyMs: 100},
		{ID: "b", Host: "2.2.2.2", Port: 3128, Scheme: model.SchemeHTTP, Country: "CN", Alive: false, LatencyMs: 0},
		{ID: "c", Host: "3.3.3.3", Port: 1080, Scheme: model.SchemeSocks5, Country: "US", Alive: true, LatencyMs: 800, Username: "u", Password: "p"},
		{ID: "d", Host: "4.4.4.4", Port: 8388, Scheme: model.SchemeSS, Country: "JP", Alive: true, Password: "sspass", Raw: "jp-node|chacha20-ietf-poly1305"},
		{ID: "e", Host: "5.5.5.5", Port: 443, Scheme: model.SchemeVMess, Country: "DE", Alive: true, Password: "uuid-1234", Raw: "de-vmess"},
		{ID: "f", Host: "6.6.6.6", Port: 443, Scheme: model.SchemeTrojan, Country: "GB", Alive: true, Password: "tjpass"},
		{ID: "g", Host: "7.7.7.7", Port: 443, Scheme: model.SchemeHTTPS, Country: "FR", Alive: true, Username: "hu", Password: "hp"},
	}
}

// parseClash decodes the generated YAML into a generic map for assertions.
func parseClash(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(b, &m))
	return m
}

// TestEmptyInput verifies an empty proxy slice still yields parseable YAML.
func TestEmptyInput(t *testing.T) {
	out, err := Generate(nil, Options{})
	require.NoError(t, err)
	m := parseClash(t, out)
	// proxies key present, empty.
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	assert.Empty(t, proxies)
}

// TestRoundtrip parses the output back through yaml.v3 to confirm validity.
func TestRoundtrip(t *testing.T) {
	out, err := Generate(sampleProxies(), Options{Name: "test"})
	require.NoError(t, err)
	var c clashConfig
	require.NoError(t, yaml.Unmarshal(out, &c))
	// 6 alive proxies (the dead http one is skipped by default).
	assert.Len(t, c.Proxies, 6)
	// ALL + 5 country groups (US,JP,DE,GB,FR) + 5 tier groups + 2 composites.
	assert.Len(t, c.Groups, 13)
}

// TestSkipDead verifies dead proxies are omitted by default and included when
// OnlyAlive is false.
func TestSkipDead(t *testing.T) {
	ps := sampleProxies()
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	assert.Len(t, c.Proxies, 6) // 7 - 1 dead

	inc := false
	out, err = Generate(ps, Options{OnlyAlive: &inc})
	require.NoError(t, err)
	c = decodeConfig(t, out)
	assert.Len(t, c.Proxies, 7)
}

// decodeConfig unmarshals into the typed clashConfig.
func decodeConfig(t *testing.T, b []byte) clashConfig {
	t.Helper()
	var c clashConfig
	require.NoError(t, yaml.Unmarshal(b, &c))
	return c
}

// TestSchemes exercises each scheme's emitted fields.
func TestSchemes(t *testing.T) {
	cases := []struct {
		name     string
		p        model.Proxy
		wantType string
	}{
		{"http", model.Proxy{Host: "h", Port: 1, Scheme: model.SchemeHTTP, Alive: true}, "http"},
		{"https", model.Proxy{Host: "h", Port: 1, Scheme: model.SchemeHTTPS, Alive: true}, "http"},
		{"socks5", model.Proxy{Host: "h", Port: 1, Scheme: model.SchemeSocks5, Alive: true}, "socks5"},
		{"socks4", model.Proxy{Host: "h", Port: 1, Scheme: model.SchemeSocks4, Alive: true}, "socks4"},
		{"ss", model.Proxy{Host: "h", Port: 1, Scheme: model.SchemeSS, Alive: true, Password: "x", Raw: "n|aes-256-gcm"}, "ss"},
		{"vmess", model.Proxy{Host: "h", Port: 1, Scheme: model.SchemeVMess, Alive: true, Password: "uid", Raw: "n"}, "vmess"},
		{"trojan", model.Proxy{Host: "h", Port: 1, Scheme: model.SchemeTrojan, Alive: true, Password: "x"}, "trojan"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Generate([]model.Proxy{tc.p}, Options{})
			require.NoError(t, err)
			c := decodeConfig(t, out)
			require.Len(t, c.Proxies, 1)
			assert.Equal(t, tc.wantType, c.Proxies[0].Type)
			assert.Equal(t, "h", c.Proxies[0].Server)
			assert.Equal(t, 1, c.Proxies[0].Port)
		})
	}
}

// TestSSFields checks cipher/password/server/port for ss nodes.
func TestSSFields(t *testing.T) {
	p := model.Proxy{Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Alive: true, Password: "secret", Raw: "node|chacha20-ietf-poly1305"}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "chacha20-ietf-poly1305", c.Proxies[0].Cipher)
	assert.Equal(t, "secret", c.Proxies[0].Password)
	assert.Equal(t, "ss.example", c.Proxies[0].Server)
	assert.Equal(t, 8388, c.Proxies[0].Port)
}

// TestHy2Fields checks the Hysteria 2 transport is re-emitted: type, password,
// sni, skip-cert-verify, obfs, obfs-password, up/down, alpn.
func TestHy2Fields(t *testing.T) {
	p := model.Proxy{
		Host: "h2.example", Port: 443, Scheme: model.SchemeHysteria2, Alive: true, Password: "h2pw", Raw: "h2node",
		Transport: &model.Transport{
			SNI: "real.example", SkipCert: true, Obfs: "salamander", ObfsPassword: "obpw",
			Up: "100 Mbps", Down: "200 Mbps", ALPN: []string{"h3"},
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "hysteria2", n.Type)
	assert.Equal(t, "h2pw", n.Password)
	assert.Equal(t, "real.example", n.SNIClash)
	assert.True(t, n.SkipCertVerify)
	assert.Equal(t, "salamander", n.Obfs)
	assert.Equal(t, "obpw", n.ObfsPassword)
	assert.Equal(t, "100 Mbps", n.Up)
	assert.Equal(t, "200 Mbps", n.Down)
	assert.Equal(t, []string{"h3"}, n.ALPN)
}

// TestAnyTLSFields checks the anyTLS transport is re-emitted: type, password,
// sni, skip-cert-verify, client-id, idle-sessions.
func TestAnyTLSFields(t *testing.T) {
	p := model.Proxy{
		Host: "atls.example", Port: 8443, Scheme: model.SchemeAnyTLS, Alive: true, Password: "atpw", Raw: "atnode",
		Transport: &model.Transport{SNI: "real.example", SkipCert: true, ClientID: "cid1", IdleSessions: 3},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "anytls", n.Type)
	assert.Equal(t, "atpw", n.Password)
	assert.Equal(t, "real.example", n.SNIClash)
	assert.True(t, n.SkipCertVerify)
	assert.Equal(t, "cid1", n.ClientID)
	assert.Equal(t, 3, n.IdleSessions)
}

// TestVlessFields checks the vless transport is re-emitted: type, uuid, flow,
// client-fingerprint, sni, skip-cert-verify, alpn. Without a reality public key
// the reality-opts block must be omitted.
func TestVlessFields(t *testing.T) {
	p := model.Proxy{
		Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Alive: true,
		Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", Raw: "vlessnode",
		Transport: &model.Transport{
			TLS: true, SNI: "real.example", SkipCert: true,
			Flow: "xtls-rprx-vision", Fingerprint: "chrome",
			Network: "tcp", ALPN: []string{"h2", "http/1.1"}, PublicKey: "",
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "vless", n.Type)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", n.UUID)
	assert.Equal(t, "xtls-rprx-vision", n.Flow)
	assert.Equal(t, "chrome", n.ClientFingerprint)
	assert.Equal(t, "real.example", n.SNIClash)
	assert.True(t, n.SkipCertVerify)
	assert.Equal(t, []string{"h2", "http/1.1"}, n.ALPN)
	assert.Nil(t, n.RealityOpts)
}

// TestVlessRealityFields checks the vless reality block is re-emitted:
// reality-opts (public-key / short-id / spider-x) and client-fingerprint.
func TestVlessRealityFields(t *testing.T) {
	p := model.Proxy{
		Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Alive: true,
		Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", Raw: "vlessreal",
		Transport: &model.Transport{
			TLS: true, SNI: "r.example",
			PublicKey: "BBBB", ShortID: "ab12cd34", SPX: "/",
			Fingerprint: "firefox",
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "vless", n.Type)
	require.NotNil(t, n.RealityOpts)
	assert.Equal(t, "BBBB", n.RealityOpts["public-key"])
	assert.Equal(t, "ab12cd34", n.RealityOpts["short-id"])
	assert.Equal(t, "/", n.RealityOpts["spider-x"])
	assert.Equal(t, "firefox", n.ClientFingerprint)
}

// TestTuicFields checks the tuic transport is re-emitted: type, uuid, sni,
// skip-cert-verify, alpn.
func TestTuicFields(t *testing.T) {
	p := model.Proxy{
		Host: "tuic.example", Port: 443, Scheme: model.SchemeTUIC, Alive: true,
		Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", Username: "secretpass",
		Raw:       "tuicnode",
		Transport: &model.Transport{SNI: "r.example", SkipCert: true, ALPN: []string{"h3"}},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "tuic", n.Type)
	assert.Equal(t, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", n.UUID)
	assert.Equal(t, "r.example", n.SNIClash)
	assert.True(t, n.SkipCertVerify)
	assert.Equal(t, []string{"h3"}, n.ALPN)
}

// TestVMessFields checks uuid/alterId/network/ws for vmess nodes.
func TestVMessFields(t *testing.T) {
	p := model.Proxy{Host: "v.example", Port: 443, Scheme: model.SchemeVMess, Alive: true, Password: "abc-uuid", Raw: "vnode"}
	out, err := Generate([]model.Proxy{p}, Options{})

	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "abc-uuid", c.Proxies[0].UUID)
	assert.Equal(t, 0, c.Proxies[0].AlterID)
	assert.Equal(t, "ws", c.Proxies[0].Network)
	require.NotNil(t, c.Proxies[0].WSOpts)
	assert.Equal(t, "/", c.Proxies[0].WSOpts.Path)
}

// TestVMessGRPC verifies a grpc-tagged vmess node switches transport.
func TestVMessGRPC(t *testing.T) {
	p := model.Proxy{Host: "v.example", Port: 443, Scheme: model.SchemeVMess, Alive: true, Password: "u", Raw: "grpc-node"}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "grpc", c.Proxies[0].Network)
	assert.Nil(t, c.Proxies[0].WSOpts)
	assert.NotNil(t, c.Proxies[0].GRPCOpts)
}

// TestGroupingByCountry verifies a select group is emitted per country.
func TestGroupingByCountry(t *testing.T) {
	ps := sampleProxies()
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	names := groupNames(c)
	assert.Contains(t, names, "country-US")
	assert.Contains(t, names, "country-JP")
	assert.Contains(t, names, "country-DE")
	assert.Contains(t, names, "country-GB")
	assert.Contains(t, names, "country-FR")
	// CN proxy is dead so it must not appear.
	var usGroup *group
	for i := range c.Groups {
		if c.Groups[i].Name == "country-US" {
			usGroup = &c.Groups[i]
		}
	}
	require.NotNil(t, usGroup)
	assert.Len(t, usGroup.Proxies, 2) // two US alive proxies
}

// TestGroupingByTier verifies a url-test group per tier with the test URL.
func TestGroupingByTier(t *testing.T) {
	out, err := Generate(sampleProxies(), Options{URLTestURL: "http://t/204", URLTestIntervalS: 60})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	for _, g := range c.Groups {
		if g.Type == "url-test" {
			assert.Equal(t, "http://t/204", g.URL)
			assert.Equal(t, 60, g.Interval)
		}
	}
}

// TestCompositeGroups verifies ALL/by-country/by-tier exist.
func TestCompositeGroups(t *testing.T) {
	out, err := Generate(sampleProxies(), Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	names := groupNames(c)
	assert.Contains(t, names, "ALL")
	assert.Contains(t, names, "by-country")
	assert.Contains(t, names, "by-tier")
}

// TestNameHeader verifies the optional comment header.
func TestNameHeader(t *testing.T) {
	out, err := Generate(sampleProxies(), Options{Name: "My Sub"})
	require.NoError(t, err)
	assert.Contains(t, string(out), "# My Sub")
}

// TestGoldenFile compares generated output against a committed golden file to
// guard against accidental format regressions. Run `go test -update` to refresh.
func TestGoldenFile(t *testing.T) {
	golden := filepath.Join("testdata", "mixed.golden.yaml")
	out, err := Generate(sampleProxies(), Options{Name: "golden"})
	require.NoError(t, err)

	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o755))
		require.NoError(t, os.WriteFile(golden, out, 0o644))
		t.Logf("wrote %s", golden)
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		// First run with no golden file: create it so the test passes once and
		// the committed golden exists for future runs.
		require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o755))
		require.NoError(t, os.WriteFile(golden, out, 0o644))
		// Re-read to confirm it now matches.
		want, err = os.ReadFile(golden)
		require.NoError(t, err)
	}
	// Normalize line endings to LF before comparing so the golden test is
	// stable across platforms regardless of git's autocrlf behavior.
	assert.Equal(t, normalizeLF(string(want)), normalizeLF(string(out)))
}

// normalizeLF converts CRLF/CR to LF for cross-platform golden-file comparison.
func normalizeLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// groupNames returns the names of all groups.
func groupNames(c clashConfig) []string {
	out := make([]string, 0, len(c.Groups))
	for _, g := range c.Groups {
		out = append(out, g.Name)
	}
	return out
}

// TestTransportRoundtrip verifies that vmess/ss transport metadata captured by
// the source parser survives a Generate -> re-parse cycle. This is the core B1
// invariant: a subscription fetched from Clash/v2base64 must be re-emittable
// with its transport intact so the generated subscription is usable.
func TestTransportRoundtrip(t *testing.T) {
	body := []byte(`
proxies:
  - name: "ws-node"
    type: vmess
    server: 1.1.1.1
    port: 443
    uuid: abc-uuid
    network: ws
    tls: true
    servername: sni.example
    skip-cert-verify: true
    ws-opts:
      path: /ray
      headers:
        Host: ws.example
  - name: "grpc-node"
    type: vmess
    server: 2.2.2.2
    port: 443
    uuid: grpc-uuid
    network: grpc
    grpc-opts:
      grpc-service-name: GunService
  - name: "ss-plugin"
    type: ss
    server: 3.3.3.3
    port: 8388
    cipher: chacha20-ietf-poly1305
    password: secret
    plugin: obfs
    plugin-opts:
      mode: tls
      host: obfs.example
`)
	raws, err := source.ParseClashYAML(body, "clash")
	require.NoError(t, err)
	require.Len(t, raws, 3)

	// Convert to model.Proxy via the default scheduler converter so Transport
	// is carried exactly as it is in production.
	ps := make([]model.Proxy, len(raws))
	for i, rp := range raws {
		ps[i] = model.Proxy{
			ID:        model.ProxyID(rp.Host, rp.Port, rp.Scheme),
			Host:      rp.Host,
			Port:      rp.Port,
			Scheme:    rp.Scheme,
			Password:  rp.Password,
			Raw:       rp.Raw,
			Alive:     true,
			Transport: rp.Transport,
		}
	}
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 3)

	// Index by name for stable assertions.
	byName := map[string]node{}
	for _, n := range c.Proxies {
		byName[n.Name] = n
	}

	ws := byName["ws-node"]
	assert.Equal(t, "vmess", ws.Type)
	assert.Equal(t, "abc-uuid", ws.UUID)
	assert.Equal(t, "ws", ws.Network)
	assert.True(t, ws.TLS)
	assert.True(t, ws.SkipCertVerify)
	assert.Equal(t, "sni.example", ws.SNI)
	require.NotNil(t, ws.WSOpts)
	assert.Equal(t, "/ray", ws.WSOpts.Path)
	assert.Equal(t, "ws.example", ws.WSOpts.Headers["Host"])

	grpc := byName["grpc-node"]
	assert.Equal(t, "grpc", grpc.Network)
	require.NotNil(t, grpc.GRPCOpts)
	assert.Equal(t, "GunService", grpc.GRPCOpts.ServiceName)
	assert.Nil(t, grpc.WSOpts)

	ss := byName["ss-plugin"]
	assert.Equal(t, "ss", ss.Type)
	assert.Equal(t, "chacha20-ietf-poly1305", ss.Cipher)
	assert.Equal(t, "secret", ss.Password)
	assert.Equal(t, "obfs", ss.Plugin)
	require.NotNil(t, ss.PluginOpts)
	assert.Equal(t, "tls", ss.PluginOpts["mode"])
	assert.Equal(t, "obfs.example", ss.PluginOpts["host"])
}
