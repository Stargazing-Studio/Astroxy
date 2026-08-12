package sub

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestSurgeEmitsSupportedProtocols verifies the [Proxy] section header is
// present, each supported protocol emits one line, and unsupported protocols
// (vless/hysteria2/tuic) are silently skipped.
func TestSurgeEmitsSupportedProtocols(t *testing.T) {
	ps := []model.Proxy{
		{Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Password: "pw",
			Transport: &model.Transport{Cipher: "aes-256-gcm"}, Name: "SS"},
		{Host: "vmess.example", Port: 443, Scheme: model.SchemeVMess, Password: "uuid",
			Transport: &model.Transport{Network: "tcp", TLS: true, SNI: "s.example"}, Name: "VM"},
		{Host: "trojan.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw",
			Transport: &model.Transport{SNI: "s.example"}, Name: "TJ"},
		{Host: "http.example", Port: 8080, Scheme: model.SchemeHTTP, Username: "u", Password: "p", Name: "HTTP"},
		{Host: "https.example", Port: 443, Scheme: model.SchemeHTTPS, Name: "HTTPS"},
		{Host: "socks5.example", Port: 1080, Scheme: model.SchemeSocks5, Username: "u", Password: "p", Name: "SK5"},
		{Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Password: "uuid", Name: "VLESS"},
		{Host: "hy2.example", Port: 443, Scheme: model.SchemeHysteria2, Password: "pw", Name: "HY2"},
	}
	out := string(Surge(ps))
	require.True(t, strings.HasPrefix(out, "[Proxy]\n"), "must start with [Proxy] section header")
	lines := nonEmptyPropLines(out)
	// 6 supported protocols emitted; vless + hy2 skipped.
	require.Len(t, lines, 6)
	// Each line carries the node name as the label.
	for _, l := range lines {
		assert.Contains(t, l, " = ", "line must be Name = type,...: %s", l)
	}
	assert.Contains(t, lines[0], "SS = ss,ss.example,8388,encrypt-method=aes-256-gcm,password=pw")
	assert.Contains(t, lines[1], "VM = vmess,vmess.example,443,username=uuid,vmess-aead=true")
	assert.Contains(t, lines[1], "tls=tlssecure")
	assert.Contains(t, lines[2], "TJ = trojan,trojan.example,443,password=pw,sni=s.example")
	assert.Contains(t, lines[3], "HTTP = http,http.example,8080,u,p")
	assert.Contains(t, lines[4], "HTTPS = https,https.example,443,tls=true")
	assert.Contains(t, lines[5], "SK5 = socks5,socks5.example,1080,u,p")
}

// TestSurgePasswordQuoting verifies a password containing a comma or space is
// double-quoted so it does not break Surge's CSV-style parser.
func TestSurgePasswordQuoting(t *testing.T) {
	p := model.Proxy{
		Host: "h", Port: 8388, Scheme: model.SchemeSS, Password: "p,ass word",
		Transport: &model.Transport{Cipher: "aes-256-gcm"}, Name: "n",
	}
	out := string(Surge([]model.Proxy{p}))
	require.Contains(t, out, `password="p,ass word"`)
}

// TestSurgeEmptyInput verifies an empty pool still emits the section header.
func TestSurgeEmptyInput(t *testing.T) {
	out := string(Surge(nil))
	assert.Equal(t, "[Proxy]\n", out)
}

// TestQuantumultEmitsServerLocal verifies the [server_local] header, the
// ", tag=Name" suffix on every line, and that unsupported protocols are
// skipped.
func TestQuantumultEmitsServerLocal(t *testing.T) {
	ps := []model.Proxy{
		{Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Password: "pw",
			Transport: &model.Transport{Cipher: "aes-256-gcm"}, Name: "SS"},
		{Host: "vmess.example", Port: 443, Scheme: model.SchemeVMess, Password: "uuid",
			Transport: &model.Transport{Network: "ws", TLS: true, SNI: "s.example", WSPath: "/ray"}, Name: "VM"},
		{Host: "trojan.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw",
			Transport: &model.Transport{SNI: "s.example"}, Name: "TJ"},
		{Host: "http.example", Port: 8080, Scheme: model.SchemeHTTP, Name: "HTTP"},
		{Host: "socks5.example", Port: 1080, Scheme: model.SchemeSocks5, Name: "SK5"},
		{Host: "anytls.example", Port: 8443, Scheme: model.SchemeAnyTLS, Password: "pw",
			Transport: &model.Transport{SNI: "s.example"}, Name: "AT"},
		{Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Password: "uuid", Name: "VLESS"},
	}
	out := string(Quantumult(ps))
	require.True(t, strings.HasPrefix(out, "[server_local]\n"))
	lines := nonEmptyPropLines(out)
	// 6 supported (vless skipped).
	require.Len(t, lines, 6)
	for _, l := range lines {
		assert.Contains(t, l, ", tag=", "every QuanX line must end with tag=Name: %s", l)
	}
	assert.Contains(t, lines[0], "shadowsocks = ss.example:8388, method=aes-256-gcm, password=pw, tag=SS")
	assert.Contains(t, lines[1], "vmess = vmess.example:443, method=")
	assert.Contains(t, lines[1], "password=uuid")
	assert.Contains(t, lines[1], "obfs=wss")
	assert.Contains(t, lines[1], "obfs-uri=/ray")
	assert.Contains(t, lines[2], "trojan = trojan.example:443, password=pw, over-tls=true")
	assert.Contains(t, lines[2], "tls-host=s.example")
	assert.Contains(t, lines[3], "http = http.example:8080")
	assert.Contains(t, lines[3], "over-tls=false")
	assert.Contains(t, lines[4], "socks5 = socks5.example:1080")
	assert.Contains(t, lines[5], "anytls = anytls.example:8443, password=pw")
}

// TestQuantumultVmessAutoCipher verifies "auto"/empty cipher defaults to
// chacha20-ietf-poly1305 (QuantumultX convention).
func TestQuantumultVmessAutoCipher(t *testing.T) {
	cases := []string{"", "auto"}
	for _, c := range cases {
		p := model.Proxy{
			Host: "h", Port: 443, Scheme: model.SchemeVMess, Password: "id",
			Transport: &model.Transport{Cipher: c}, Name: "n",
		}
		out := string(Quantumult([]model.Proxy{p}))
		assert.Contains(t, out, "method=chacha20-ietf-poly1305", "cipher=%q", c)
	}
}

// TestQuantumultEmptyInput verifies an empty pool still emits the header.
func TestQuantumultEmptyInput(t *testing.T) {
	out := string(Quantumult(nil))
	assert.Equal(t, "[server_local]\n", out)
}

// TestLoonEmitsProxySection verifies the [Proxy] header, the "Name = type,..."
// format, and that unsupported protocols are skipped.
func TestLoonEmitsProxySection(t *testing.T) {
	ps := []model.Proxy{
		{Host: "ss.example", Port: 8388, Scheme: model.SchemeSS, Password: "pw",
			Transport: &model.Transport{Cipher: "aes-256-gcm"}, Name: "SS"},
		{Host: "vmess.example", Port: 443, Scheme: model.SchemeVMess, Password: "uuid",
			Transport: &model.Transport{Network: "ws", TLS: true, SNI: "s.example", WSPath: "/ray"}, Name: "VM"},
		{Host: "trojan.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw",
			Transport: &model.Transport{SNI: "s.example"}, Name: "TJ"},
		{Host: "http.example", Port: 8080, Scheme: model.SchemeHTTP, Username: "u", Password: "p", Name: "HTTP"},
		{Host: "https.example", Port: 443, Scheme: model.SchemeHTTPS, Name: "HTTPS"},
		{Host: "socks5.example", Port: 1080, Scheme: model.SchemeSocks5, Name: "SK5"},
		{Host: "hy2.example", Port: 443, Scheme: model.SchemeHysteria2, Password: "pw",
			Transport: &model.Transport{SNI: "s.example"}, Name: "HY2"},
		{Host: "anytls.example", Port: 8443, Scheme: model.SchemeAnyTLS, Password: "pw",
			Transport: &model.Transport{SNI: "s.example"}, Name: "AT"},
		{Host: "vless.example", Port: 443, Scheme: model.SchemeVLESS, Password: "uuid", Name: "VLESS"},
		{Host: "tuic.example", Port: 8443, Scheme: model.SchemeTUIC, Password: "uuid", Name: "TUIC"},
	}
	out := string(Loon(ps))
	require.True(t, strings.HasPrefix(out, "[Proxy]\n"))
	lines := nonEmptyPropLines(out)
	// 8 supported (vless + tuic skipped).
	require.Len(t, lines, 8)
	for _, l := range lines {
		assert.Contains(t, l, " = ", "line must be Name = type,...: %s", l)
	}
	assert.Contains(t, lines[0], `SS = Shadowsocks,ss.example,8388,aes-256-gcm,"pw"`)
	assert.Contains(t, lines[1], "VM = vmess,vmess.example,443,")
	assert.Contains(t, lines[1], `"uuid"`)
	assert.Contains(t, lines[1], "over-tls=true")
	assert.Contains(t, lines[1], "tls-name=s.example")
	assert.Contains(t, lines[1], "transport=ws")
	assert.Contains(t, lines[1], "path=/ray")
	assert.Contains(t, lines[2], "TJ = trojan,trojan.example,443,")
	assert.Contains(t, lines[2], "tls-name=s.example")
	assert.Contains(t, lines[5], "SK5 = socks5,socks5.example,1080")
	assert.Contains(t, lines[6], "HY2 = hysteria2,hy2.example,443,")
	assert.Contains(t, lines[7], "AT = anytls,anytls.example,8443,")
}

// TestLoonPasswordEscape verifies a double-quote inside a password is escaped.
func TestLoonPasswordEscape(t *testing.T) {
	p := model.Proxy{
		Host: "h", Port: 8388, Scheme: model.SchemeSS, Password: `p"w`,
		Transport: &model.Transport{Cipher: "aes-256-gcm"}, Name: "n",
	}
	out := string(Loon([]model.Proxy{p}))
	require.Contains(t, out, `"p\"w"`)
}

// TestLoonEmptyInput verifies an empty pool still emits the header.
func TestLoonEmptyInput(t *testing.T) {
	out := string(Loon(nil))
	assert.Equal(t, "[Proxy]\n", out)
}

// nonEmptyPropLines strips the leading section header ([Proxy] / [server_local])
// and returns the non-empty node lines.
func nonEmptyPropLines(s string) []string {
	rest := strings.TrimPrefix(s, "[Proxy]\n")
	rest = strings.TrimPrefix(rest, "[server_local]\n")
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(rest), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}
