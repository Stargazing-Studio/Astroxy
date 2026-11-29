package singbox

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/clienttemplate"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func fixtures() []model.Proxy {
	uuid := "bf000d23-0752-40b4-affe-68f7707a9661"
	ps := []model.Proxy{}
	for _, scheme := range []string{"http", "https", "socks4", "socks5", "ss", "vmess", "vless", "trojan", "hysteria2", "tuic", "anytls"} {
		p := model.Proxy{ID: scheme, Name: scheme, Host: "example.com", Port: 443, Scheme: scheme, Password: "fixture-password", Username: "fixture-user"}
		if scheme == "vmess" || scheme == "vless" || scheme == "tuic" {
			p.Password = uuid
		}
		ps = append(ps, p)
	}
	for _, network := range []string{"ws", "grpc", "h2"} {
		ps = append(ps, model.Proxy{ID: network, Name: network, Host: "example.com", Port: 443, Scheme: "vless", Password: uuid, Transport: &model.Transport{TLS: true, Network: network, SNI: "example.com", WSPath: "/proxy", WSHeaders: map[string]string{"Host": "example.com"}, GRPCService: "proxy", H2Opts: map[string]any{"host": []string{"example.com"}, "path": "/proxy"}}})
	}
	ps = append(ps, model.Proxy{ID: "reality", Name: "Reality", Host: "example.com", Port: 443, Scheme: "vless", Password: uuid, Transport: &model.Transport{TLS: true, Flow: "xtls-rprx-vision", SNI: "example.com", Fingerprint: "chrome", PublicKey: "jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0", ShortID: "0123456789abcdef"}})
	return ps
}

func TestTransportFidelity(t *testing.T) {
	ps := fixtures()
	for _, p := range ps {
		_, err := Outbound(p)
		require.NoError(t, err, p.ID)
	}
	o, err := Outbound(ps[5])
	require.NoError(t, err)
	require.NotContains(t, o, "transport")
	require.NotContains(t, o, "tls")
	o, err = Outbound(ps[11])
	require.NoError(t, err)
	require.Equal(t, "/proxy", o["transport"].(map[string]any)["path"])
	require.Equal(t, "example.com", o["tls"].(map[string]any)["server_name"])
	bad := ps[5]
	bad.Password = "invalid"
	require.False(t, Renderable(bad))
	bad = ps[11]
	tr := *bad.Transport
	tr.Network = "xhttp"
	bad.Transport = &tr
	require.False(t, Renderable(bad))
	data, err := Generate(nil, nil)
	require.NoError(t, err)
	var empty map[string]any
	require.NoError(t, json.Unmarshal(data, &empty))
	require.Equal(t, "reject", empty["route"].(map[string]any)["rules"].([]any)[0].(map[string]any)["action"])
}

func TestCustomVLESSIDMatchesXrayMapping(t *testing.T) {
	o, err := Outbound(model.Proxy{Scheme: "vless", Host: "proxy.example", Port: 443, Password: "custom-test-user"})
	require.NoError(t, err)
	require.Equal(t, "694bbf12-67ba-5ec5-9dee-2e47c5b22c00", o["uuid"])
}

func TestNativeCoreConfigChecks(t *testing.T) {
	for _, format := range []string{"sing-box", "mihomo"} {
		t.Run(format, func(t *testing.T) {
			core := os.Getenv("ASTROXY_SINGBOX_TEST_BINARY")
			if format == "mihomo" {
				core = os.Getenv("ASTROXY_MIHOMO_TEST_BINARY")
			}
			if core == "" {
				t.Skip("native core binary not configured")
			}
			for _, empty := range []bool{false, true} {
				ps := fixtures()
				chained := ps[6]
				chained.Name = "Relay"
				chained.Relays = []model.RelayHop{{Scheme: "http", Host: "first.example", Port: 8080}, {Scheme: "socks5", Host: "second.example", Port: 1080}}
				ps = append(ps, chained)
				if empty {
					ps = nil
				}
				var data []byte
				var err error
				if format == "sing-box" {
					template, e := clienttemplate.Parse(format, `{"route":{"rules":[{"domain_suffix":["internal.example"],"action":"route","outbound":"DIRECT"}]}}`)
					require.NoError(t, e)
					data, err = Generate(ps, template)
				} else {
					filtered := []model.Proxy{}
					for _, p := range ps {
						if clash.MihomoRenderable(p) {
							filtered = append(filtered, p)
						}
					}
					template, e := clienttemplate.Parse(format, "rules:\n - DOMAIN-SUFFIX,internal.example,DIRECT\n - MATCH,ASTROXY\n")
					require.NoError(t, e)
					data, err = clash.GenerateMihomo(filtered, template)
				}
				require.NoError(t, err)
				dir := t.TempDir()
				file := filepath.Join(dir, "config.json")
				require.NoError(t, os.WriteFile(file, data, 0600))
				args := []string{"check", "-c", file}
				if format == "mihomo" {
					args = []string{"-t", "-d", dir, "-f", file}
				}
				cmd := exec.Command(core, args...)
				output, e := cmd.CombinedOutput()
				require.NoError(t, e, string(output))
			}
		})
	}
}
