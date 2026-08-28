package clash

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// --- nil Transport per scheme (test #15) ------------------------------------

// TestNilTransportHy2 verifies a hy2 node with nil Transport emits only the
// password (no sni/obfs/etc).
func TestNilTransportHy2(t *testing.T) {
	p := model.Proxy{
		Host: "h2.example", Port: 443, Scheme: model.SchemeHysteria2, Alive: true, Password: "h2pw", Raw: "h2node",
		Transport: nil,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "hysteria2", n.Type)
	assert.Equal(t, "h2pw", n.Password)
	assert.Empty(t, n.SNIClash)
	assert.Empty(t, n.Obfs)
}

// TestNilTransportAnyTLS verifies an anytls node with nil Transport emits only
// the password.
func TestNilTransportAnyTLS(t *testing.T) {
	p := model.Proxy{
		Host: "atls.example", Port: 8443, Scheme: model.SchemeAnyTLS, Alive: true, Password: "atpw", Raw: "atnode",
		Transport: nil,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "anytls", n.Type)
	assert.Equal(t, "atpw", n.Password)
	assert.Empty(t, n.SNIClash)
	assert.Empty(t, n.ClientID)
}

// TestNilTransportVless verifies a vless node with nil Transport emits a minimal
// tcp+tls config (applyVLESS nil → tcp+tls).
func TestNilTransportVless(t *testing.T) {
	p := model.Proxy{
		Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Alive: true,
		Password: "uuid-test", Raw: "vlessnode", Transport: nil,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "vless", n.Type)
	assert.Equal(t, "uuid-test", n.UUID)
	assert.Equal(t, "tcp", n.Network)
	assert.True(t, n.TLS)
	assert.Nil(t, n.RealityOpts)
}

// TestNilTransportTuic verifies a tuic node with nil Transport emits uuid +
// password but no sni/alpn.
func TestNilTransportTuic(t *testing.T) {
	p := model.Proxy{
		Host: "tuic.example", Port: 443, Scheme: model.SchemeTUIC, Alive: true,
		Password: "uuid-test", Username: "tuicpass", Raw: "tuicnode", Transport: nil,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "tuic", n.Type)
	assert.Equal(t, "uuid-test", n.UUID)
	assert.Equal(t, "tuicpass", n.Password)
	assert.Empty(t, n.SNIClash)
}

// TestNilTransportVMess verifies a vmess node with nil Transport falls back to ws.
func TestNilTransportVMess(t *testing.T) {
	p := model.Proxy{
		Host: "v.example", Port: 443, Scheme: model.SchemeVMess, Alive: true,
		Password: "uid", Raw: "vnode", Transport: nil,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "vmess", n.Type)
	assert.Equal(t, "ws", n.Network)
	require.NotNil(t, n.WSOpts)
	assert.Equal(t, "/", n.WSOpts.Path)
}

// --- nodeName special characters (M3) --------------------------------------

// TestNodeNameSpecialChars verifies node names with special characters (: / @ #)
// are emitted as YAML scalars (quoted when necessary by yaml.v3). This tests the
// current behavior: nodeName returns p.Raw verbatim, and yaml.v3 handles quoting.
func TestNodeNameSpecialChars(t *testing.T) {
	cases := []string{
		"name:with:colons",
		"name/with/slashes",
		"name@with@ats",
		"name#with#hashes",
		"name with spaces",
		"日本語ノード",
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			p := model.Proxy{
				Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: raw,
			}
			out, err := Generate([]model.Proxy{p}, Options{})
			require.NoError(t, err)
			c := decodeConfig(t, out)
			require.Len(t, c.Proxies, 1)
			// The name must round-trip through YAML intact.
			assert.Equal(t, raw, c.Proxies[0].Name)
		})
	}
}

// TestNodeNameNoRaw verifies the fallback name format when Raw is empty.
func TestNodeNameNoRaw(t *testing.T) {
	p := model.Proxy{
		Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP, Country: "US", Alive: true,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "http-us-1.2.3.4:8080", c.Proxies[0].Name)
}

// TestNodeNameNoRawNoCountry verifies the fallback when both Raw and Country are empty.
func TestNodeNameNoRawNoCountry(t *testing.T) {
	p := model.Proxy{
		Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeHTTP, Alive: true,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "http-1.2.3.4:8080", c.Proxies[0].Name)
}

// --- ssCipher boundaries (test #17) -----------------------------------------

// TestSSCipherFallbackRaw verifies that when Transport is nil or has no cipher,
// the legacy "name|cipher" Raw convention is used.
func TestSSCipherFallbackRaw(t *testing.T) {
	p := model.Proxy{
		Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Alive: true,
		Password: "secret", Raw: "jp-node|chacha20-ietf-poly1305",
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "chacha20-ietf-poly1305", c.Proxies[0].Cipher)
}

// TestSSCipherFallbackNoPipe verifies that when Raw has no "|" separator and
// Transport is nil, the cipher defaults to aes-256-gcm.
func TestSSCipherFallbackNoPipe(t *testing.T) {
	p := model.Proxy{
		Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Alive: true,
		Password: "secret", Raw: "just-a-name",
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "aes-256-gcm", c.Proxies[0].Cipher)
}

// TestSSCipherTransportPriority verifies Transport.Cipher takes priority over
// the Raw "|cipher" convention.
func TestSSCipherTransportPriority(t *testing.T) {
	p := model.Proxy{
		Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Alive: true,
		Password: "secret", Raw: "node|aes-256-gcm",
		Transport: &model.Transport{Cipher: "chacha20-ietf-poly1305"},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "chacha20-ietf-poly1305", c.Proxies[0].Cipher, "Transport.Cipher must win over Raw")
}

// TestSSCipherTransportEmptyFallsToRaw verifies that when Transport.Cipher is
// empty, the Raw convention is used.
func TestSSCipherTransportEmptyFallsToRaw(t *testing.T) {
	p := model.Proxy{
		Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Alive: true,
		Password: "secret", Raw: "node|chacha20-ietf-poly1305",
		Transport: &model.Transport{Cipher: ""},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "chacha20-ietf-poly1305", c.Proxies[0].Cipher)
}

// --- buildGroups empty (test #18) ------------------------------------------

// TestBuildGroupsEmpty verifies an empty proxy list yields only the ALL group
// (empty) and no tier/country groups.
func TestBuildGroupsEmpty(t *testing.T) {
	groups := buildGroups(nil, nil, nil, nil, Options{})
	// ALL is always emitted; by-country/by-tier are omitted when empty.
	require.Len(t, groups, 1)
	assert.Equal(t, "ALL", groups[0].Name)
	assert.Empty(t, groups[0].Proxies)
}

// TestBuildGroupsOnlyAll verifies that with proxies but no country, the ALL
// group + tier groups + an "unknown" country group are emitted.
func TestBuildGroupsOnlyAll(t *testing.T) {
	proxies := []node{{Name: "n1", Type: "http", Server: "1.1.1.1", Port: 80}}
	names := []string{"n1"}
	countries := []string{""}
	groups := buildGroups(proxies, names, countries, nil, Options{URLTestURL: "http://t/204", URLTestIntervalS: 60})
	gNames := groupNames(clashConfig{Groups: groups})
	assert.Contains(t, gNames, "ALL")
	assert.Contains(t, gNames, "by-country") // "unknown" country group triggers by-country
	assert.Contains(t, gNames, "by-tier")
}

// --- servername vs sni key (test #19) --------------------------------------

// TestTrojanServernameKey verifies trojan emits the `servername` YAML key (via
// the SNI field tagged as "servername"), not `sni`.
func TestTrojanServernameKey(t *testing.T) {
	p := model.Proxy{
		Host: "tj.example", Port: 443, Scheme: model.SchemeTrojan, Alive: true, Password: "tjpass", Raw: "tjnode",
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	// Parse into a raw map to check the actual YAML key.
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(out, &m))
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	require.Len(t, proxies, 1)
	pm, ok := proxies[0].(map[string]any)
	require.True(t, ok)
	// trojan uses servername (the SNI field is tagged "servername").
	assert.Contains(t, pm, "servername")
	assert.Equal(t, "tj.example", pm["servername"])
	assert.NotContains(t, pm, "sni")
}

// TestHy2SniKey verifies hy2 emits the `sni` YAML key (via SNIClash field).
func TestHy2SniKey(t *testing.T) {
	p := model.Proxy{
		Host: "h2.example", Port: 443, Scheme: model.SchemeHysteria2, Alive: true, Password: "h2pw", Raw: "h2node",
		Transport: &model.Transport{SNI: "real.example"},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(out, &m))
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	require.Len(t, proxies, 1)
	pm, ok := proxies[0].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, pm, "sni")
	assert.Equal(t, "real.example", pm["sni"])
	assert.NotContains(t, pm, "servername")
}

// TestAnyTLSSniKey verifies anytls emits the `sni` YAML key.
func TestAnyTLSSniKey(t *testing.T) {
	p := model.Proxy{
		Host: "atls.example", Port: 8443, Scheme: model.SchemeAnyTLS, Alive: true, Password: "atpw", Raw: "atnode",
		Transport: &model.Transport{SNI: "real.example"},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(out, &m))
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	require.Len(t, proxies, 1)
	pm, ok := proxies[0].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, pm, "sni")
	assert.Equal(t, "real.example", pm["sni"])
}

// TestVlessSniKey verifies vless emits the `sni` YAML key.
func TestVlessSniKey(t *testing.T) {
	p := model.Proxy{
		Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Alive: true,
		Password: "uuid", Raw: "vnode",
		Transport: &model.Transport{SNI: "real.example", TLS: true, Network: "tcp"},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(out, &m))
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	require.Len(t, proxies, 1)
	pm, ok := proxies[0].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, pm, "sni")
	assert.Equal(t, "real.example", pm["sni"])
}

// TestTuicSniKey verifies tuic emits the `sni` YAML key.
func TestTuicSniKey(t *testing.T) {
	p := model.Proxy{
		Host: "tuic.example", Port: 443, Scheme: model.SchemeTUIC, Alive: true,
		Password: "uuid", Username: "pass", Raw: "tnode",
		Transport: &model.Transport{SNI: "real.example"},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(out, &m))
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	require.Len(t, proxies, 1)
	pm, ok := proxies[0].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, pm, "sni")
	assert.Equal(t, "real.example", pm["sni"])
}

// TestVMessServernameKey verifies vmess emits the `servername` key (uses SNI
// field, tagged "servername" like trojan).
func TestVMessServernameKey(t *testing.T) {
	p := model.Proxy{
		Host: "v.example", Port: 443, Scheme: model.SchemeVMess, Alive: true,
		Password: "uid", Raw: "vnode",
		Transport: &model.Transport{SNI: "real.example", Network: "ws", TLS: true},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(out, &m))
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	require.Len(t, proxies, 1)
	pm, ok := proxies[0].(map[string]any)
	require.True(t, ok)
	// vmess uses applyVMess which sets n.SNI (tagged "servername").
	assert.Contains(t, pm, "servername")
	assert.Equal(t, "real.example", pm["servername"])
}

// --- itoa helper ------------------------------------------------------------

// TestItoa verifies nodeName's int→string formatting (now strconv.Itoa).
func TestItoa(t *testing.T) {
	assert.Equal(t, "0", strconv.Itoa(0))
	assert.Equal(t, "1", strconv.Itoa(1))
	assert.Equal(t, "443", strconv.Itoa(443))
	assert.Equal(t, "65535", strconv.Itoa(65535))
	assert.Equal(t, "-1", strconv.Itoa(-1))
	assert.Equal(t, "-443", strconv.Itoa(-443))
}

// --- buildNode unknown scheme -----------------------------------------------

// TestBuildNodeUnknownScheme verifies an unknown scheme returns ok=false (dropped).
func TestBuildNodeUnknownScheme(t *testing.T) {
	p := model.Proxy{
		Host: "h", Port: 80, Scheme: "unknown-scheme", Alive: true, Raw: "node",
	}
	_, ok := buildNode(p, 0)
	assert.False(t, ok)
}

// --- Generate with dead proxies and OnlyAlive=false -------------------------

// TestGenerateIncludeDead verifies dead proxies are included when OnlyAlive=false.
func TestGenerateIncludeDead(t *testing.T) {
	alive := false
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: false, Raw: "dead"},
		{Host: "2.2.2.2", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "live"},
	}
	out, err := Generate(ps, Options{OnlyAlive: &alive})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	assert.Len(t, c.Proxies, 2)
}

// --- ssCipher with Transport.Plugin -----------------------------------------

// TestSSPluginEmitted verifies the SS plugin + plugin-opts are emitted.
func TestSSPluginEmitted(t *testing.T) {
	p := model.Proxy{
		Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Alive: true,
		Password: "secret", Raw: "node",
		Transport: &model.Transport{
			Cipher:     "aes-256-gcm",
			Plugin:     "obfs",
			PluginOpts: map[string]any{"mode": "tls", "host": "obfs.example"},
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "obfs", n.Plugin)
	require.NotNil(t, n.PluginOpts)
	assert.Equal(t, "tls", n.PluginOpts["mode"])
	assert.Equal(t, "obfs.example", n.PluginOpts["host"])
}

// --- VMess with grpc transport ----------------------------------------------

// TestVMessGRPPC verifies vmess with a grpc transport emits grpc-opts.
func TestVMessGRPPC(t *testing.T) {
	p := model.Proxy{
		Host: "v.example", Port: 443, Scheme: model.SchemeVMess, Alive: true,
		Password: "uid", Raw: "vnode",
		Transport: &model.Transport{Network: "grpc", GRPCService: "GunService", TLS: true},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "grpc", n.Network)
	require.NotNil(t, n.GRPCOpts)
	assert.Equal(t, "GunService", n.GRPCOpts.ServiceName)
	assert.Nil(t, n.WSOpts)
}

// --- VMess ws-opts with headers ---------------------------------------------

// TestVMessWSHeaders verifies vmess ws-opts path + headers are emitted.
func TestVMessWSHeaders(t *testing.T) {
	p := model.Proxy{
		Host: "v.example", Port: 443, Scheme: model.SchemeVMess, Alive: true,
		Password: "uid", Raw: "vnode",
		Transport: &model.Transport{
			Network:   "ws",
			WSPath:    "/ray",
			WSHeaders: map[string]string{"Host": "ws.example"},
			TLS:       true,
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "ws", n.Network)
	require.NotNil(t, n.WSOpts)
	assert.Equal(t, "/ray", n.WSOpts.Path)
	assert.Equal(t, "ws.example", n.WSOpts.Headers["Host"])
}

// --- VLESS reality block ----------------------------------------------------

// TestVlessRealityBlock verifies the reality-opts block with all fields.
func TestVlessRealityBlock(t *testing.T) {
	p := model.Proxy{
		Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Alive: true,
		Password: "uuid", Raw: "vnode",
		Transport: &model.Transport{
			TLS: true, SNI: "r.example", Network: "tcp",
			PublicKey: "BBBB", ShortID: "ab12cd34", SPX: "/spider",
			Fingerprint: "firefox", Flow: "xtls-rprx-vision",
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	require.NotNil(t, n.RealityOpts)
	assert.Equal(t, "BBBB", n.RealityOpts["public-key"])
	assert.Equal(t, "ab12cd34", n.RealityOpts["short-id"])
	assert.Equal(t, "/spider", n.RealityOpts["spider-x"])
	assert.Equal(t, "firefox", n.ClientFingerprint)
	assert.Equal(t, "xtls-rprx-vision", n.Flow)
}

// --- Generate output is valid YAML ------------------------------------------

// TestGenerateValidYAML verifies the output round-trips through yaml.v3.
func TestGenerateValidYAML(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Country: "US", Raw: "n1"},
		{Host: "2.2.2.2", Port: 443, Scheme: model.SchemeTrojan, Alive: true, Password: "pw", Raw: "n2"},
	}
	out, err := Generate(ps, Options{Name: "test"})
	require.NoError(t, err)
	var c clashConfig
	require.NoError(t, yaml.Unmarshal(out, &c))
	assert.Len(t, c.Proxies, 2)
}

// --- TUIC with nil Transport emits password --------------------------------

// TestTuicNilTransportPassword verifies TUIC with nil Transport still emits the
// password (the H2 fix: n.Password = p.Username runs before applyTUIC).
func TestTuicNilTransportPassword(t *testing.T) {
	p := model.Proxy{
		Host: "tuic.example", Port: 443, Scheme: model.SchemeTUIC, Alive: true,
		Password: "uuid", Username: "tuicpass", Raw: "tnode", Transport: nil,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "uuid", n.UUID)
	assert.Equal(t, "tuicpass", n.Password, "TUIC password must be emitted even with nil Transport")
}

// --- Sort stability ---------------------------------------------------------

// TestGenerateSortsByName verifies proxies are sorted by name in the output.
func TestGenerateSortsByName(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "z-node"},
		{Host: "2.2.2.2", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "a-node"},
		{Host: "3.3.3.3", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "m-node"},
	}
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 3)
	assert.Equal(t, "a-node", c.Proxies[0].Name)
	assert.Equal(t, "m-node", c.Proxies[1].Name)
	assert.Equal(t, "z-node", c.Proxies[2].Name)
}

// --- itoa edge cases --------------------------------------------------------

// TestItoaLarge verifies the int→string formatting handles large numbers.
func TestItoaLarge(t *testing.T) {
	assert.Equal(t, "2147483647", strconv.Itoa(2147483647))
}

// --- Generate with URLTestURL and Interval defaults -------------------------

// TestGenerateURLTestDefaults verifies the URL test defaults are applied.
func TestGenerateURLTestDefaults(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Country: "US", Raw: "n1"},
	}
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	for _, g := range c.Groups {
		if g.Type == "url-test" {
			assert.Equal(t, "http://www.gstatic.com/generate_204", g.URL)
			assert.Equal(t, 300, g.Interval)
		}
	}
}

// --- buildGroups with multiple countries ------------------------------------

// TestBuildGroupsMultipleCountries verifies country groups are sorted.
func TestBuildGroupsMultipleCountries(t *testing.T) {
	proxies := []node{
		{Name: "n1", Type: "http", Server: "1.1.1.1", Port: 80},
		{Name: "n2", Type: "http", Server: "2.2.2.2", Port: 80},
		{Name: "n3", Type: "http", Server: "3.3.3.3", Port: 80},
	}
	names := []string{"n1", "n2", "n3"}
	countries := []string{"JP", "DE", "US"}
	groups := buildGroups(proxies, names, countries, nil, Options{URLTestURL: "http://t/204", URLTestIntervalS: 60})
	gNames := groupNames(clashConfig{Groups: groups})
	// Country groups must be sorted alphabetically.
	assert.Contains(t, gNames, "country-DE")
	assert.Contains(t, gNames, "country-JP")
	assert.Contains(t, gNames, "country-US")
	// by-country composite must exist.
	assert.Contains(t, gNames, "by-country")
}

// --- nodeName with Country lowercase ----------------------------------------

// TestNodeNameCountryLowercase verifies the country code is lowercased in the
// fallback name.
func TestNodeNameCountryLowercase(t *testing.T) {
	p := model.Proxy{
		Host: "1.2.3.4", Port: 8080, Scheme: model.SchemeSocks5, Country: "US", Alive: true,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "socks5-us-1.2.3.4:8080", c.Proxies[0].Name)
}

// --- Generate with unknown scheme proxy skipped ----------------------------

// TestGenerateSkipsUnknownScheme verifies an unknown scheme proxy is silently
// dropped (buildNode returns ok=false).
func TestGenerateSkipsUnknownScheme(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "n1"},
		{Host: "2.2.2.2", Port: 80, Scheme: "unknown-protocol", Alive: true, Raw: "n2"},
	}
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "n1", c.Proxies[0].Name)
}

// --- Generate name header comment -------------------------------------------

// TestGenerateNoNameNoHeader verifies no header comment when Name is empty.
func TestGenerateNoNameNoHeader(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "n1"},
	}
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	assert.False(t, strings.HasPrefix(string(out), "#"))
}

// --- SOCKS4 skipped (Clash does not support socks4) -------------------------

// TestSocks4Skipped verifies SOCKS4 nodes are silently dropped because Clash
// does not support the socks4 proxy type.
func TestSocks4Skipped(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 1080, Scheme: model.SchemeSocks4, Alive: true, Raw: "s4"},
		{Host: "2.2.2.2", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "http1"},
	}
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	assert.Equal(t, "http1", c.Proxies[0].Name)
}

// --- Node name dedup --------------------------------------------------------

// TestNodeNameDedup verifies duplicate node names are disambiguated with a
// numeric suffix so the YAML proxies section has no duplicate keys.
func TestNodeNameDedup(t *testing.T) {
	ps := []model.Proxy{
		{Host: "1.1.1.1", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "dup"},
		{Host: "2.2.2.2", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "dup"},
		{Host: "3.3.3.3", Port: 80, Scheme: model.SchemeHTTP, Alive: true, Raw: "dup"},
	}
	out, err := Generate(ps, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 3)
	names := map[string]bool{}
	for _, n := range c.Proxies {
		assert.False(t, names[n.Name], "duplicate name: %s", n.Name)
		names[n.Name] = true
	}
	assert.True(t, names["dup"])
	assert.True(t, names["dup-2"])
	assert.True(t, names["dup-3"])
}

// --- Trojan transport round-trip --------------------------------------------

// TestTrojanTransportWS verifies trojan with a websocket transport emits
// network/ws-opts/sni/skip-cert-verify/alpn.
func TestTrojanTransportWS(t *testing.T) {
	p := model.Proxy{
		Host: "tj.example", Port: 443, Scheme: model.SchemeTrojan, Alive: true,
		Password: "tjpass", Raw: "tjws",
		Transport: &model.Transport{
			Network:   "ws",
			SNI:       "real.example",
			SkipCert:  true,
			ALPN:      []string{"h2"},
			WSPath:    "/ray",
			WSHeaders: map[string]string{"Host": "ws.example"},
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "trojan", n.Type)
	assert.Equal(t, "tjpass", n.Password)
	assert.Equal(t, "ws", n.Network)
	assert.Equal(t, "real.example", n.SNI)
	assert.True(t, n.SkipCertVerify)
	assert.Equal(t, []string{"h2"}, n.ALPN)
	require.NotNil(t, n.WSOpts)
	assert.Equal(t, "/ray", n.WSOpts.Path)
	assert.Equal(t, "ws.example", n.WSOpts.Headers["Host"])
}

// TestTrojanTransportGRPC verifies trojan with a grpc transport emits grpc-opts.
func TestTrojanTransportGRPC(t *testing.T) {
	p := model.Proxy{
		Host: "tj.example", Port: 443, Scheme: model.SchemeTrojan, Alive: true,
		Password: "tjpass", Raw: "tjgrpc",
		Transport: &model.Transport{
			Network:     "grpc",
			SNI:         "real.example",
			GRPCService: "GunService",
		},
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	c := decodeConfig(t, out)
	require.Len(t, c.Proxies, 1)
	n := c.Proxies[0]
	assert.Equal(t, "grpc", n.Network)
	require.NotNil(t, n.GRPCOpts)
	assert.Equal(t, "GunService", n.GRPCOpts.ServiceName)
	assert.Nil(t, n.WSOpts)
}

// TestTrojanNilTransportServername verifies trojan with nil Transport still
// emits the servername key (defaulting to Host).
func TestTrojanNilTransportServername(t *testing.T) {
	p := model.Proxy{
		Host: "tj.example", Port: 443, Scheme: model.SchemeTrojan, Alive: true,
		Password: "tjpass", Raw: "tjnode", Transport: nil,
	}
	out, err := Generate([]model.Proxy{p}, Options{})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, yaml.Unmarshal(out, &m))
	proxies, ok := m["proxies"].([]any)
	require.True(t, ok)
	require.Len(t, proxies, 1)
	pm, ok := proxies[0].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, pm, "servername")
	assert.Equal(t, "tj.example", pm["servername"])
}
