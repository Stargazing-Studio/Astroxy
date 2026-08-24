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

// TestSurgeTransportFidelity exercises the gRPC and ALPN branches added to the
// Surge vmess/trojan emitters. Each row asserts the substrings that must be
// present and (when non-empty) the substrings that must be absent, so a
// regression that re-drops a transport field fails loudly.
func TestSurgeTransportFidelity(t *testing.T) {
	cases := []struct {
		name    string
		proxy   model.Proxy
		want    []string
		notWant []string
	}{
		{
			name: "vmess grpc+tls+alpn+service",
			proxy: model.Proxy{
				Host: "g.example", Port: 443, Scheme: model.SchemeVMess, Password: "id", Name: "G1",
				Transport: &model.Transport{Network: "grpc", TLS: true, SNI: "s.example",
					ALPN: []string{"h2", "http/1.1"}, GRPCService: "v2ray-tls"},
			},
			want: []string{"grpc=true", "grpc-service-name=v2ray-tls", "tls-alpn=h2,http/1.1", "tls=tlssecure", "sni=s.example"},
		},
		{
			name: "vmess grpc no tls no service",
			proxy: model.Proxy{
				Host: "g2.example", Port: 443, Scheme: model.SchemeVMess, Password: "id", Name: "G2",
				Transport: &model.Transport{Network: "grpc"},
			},
			want:    []string{"grpc=true"},
			notWant: []string{"grpc-service-name=", "tls-alpn=", "tls=tlssecure"},
		},
		{
			name: "trojan grpc+alpn",
			proxy: model.Proxy{
				Host: "tg.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw", Name: "TG",
				Transport: &model.Transport{Network: "grpc", TLS: true, SNI: "s.example",
					ALPN: []string{"h2"}, GRPCService: "gun"},
			},
			want: []string{"grpc=true", "grpc-service-name=gun", "tls-alpn=h2", "tls=tlssecure", "sni=s.example"},
		},
		{
			name: "trojan alpn no grpc",
			proxy: model.Proxy{
				Host: "ta.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw", Name: "TA",
				Transport: &model.Transport{TLS: true, SNI: "s.example", ALPN: []string{"h2"}},
			},
			want:    []string{"tls-alpn=h2", "sni=s.example"},
			notWant: []string{"grpc=true", "tls=tlssecure"},
		},
		{
			name: "trojan alpn only emitted with tls",
			proxy: model.Proxy{
				Host: "tn.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw", Name: "TN",
				Transport: &model.Transport{ALPN: []string{"h2"}},
			},
			notWant: []string{"tls-alpn="},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := string(Surge([]model.Proxy{tc.proxy}))
			for _, w := range tc.want {
				assert.Contains(t, out, w)
			}
			for _, nw := range tc.notWant {
				assert.NotContains(t, out, nw)
			}
		})
	}
}

// TestLoonTransportFidelity exercises the gRPC, ALPN, and socks5-over-TLS
// branches added to the Loon emitters.
func TestLoonTransportFidelity(t *testing.T) {
	cases := []struct {
		name    string
		proxy   model.Proxy
		want    []string
		notWant []string
	}{
		{
			name: "vmess grpc+tls+alpn+service",
			proxy: model.Proxy{
				Host: "g.example", Port: 443, Scheme: model.SchemeVMess, Password: "id", Name: "G1",
				Transport: &model.Transport{Network: "grpc", TLS: true, SNI: "s.example",
					ALPN: []string{"h2", "http/1.1"}, GRPCService: "v2ray-tls"},
			},
			want: []string{"transport=grpc", "grpc-service-name=v2ray-tls", "alpn=h2,http/1.1", "over-tls=true", "tls-name=s.example"},
		},
		{
			name: "vmess grpc no service",
			proxy: model.Proxy{
				Host: "g2.example", Port: 443, Scheme: model.SchemeVMess, Password: "id", Name: "G2",
				Transport: &model.Transport{Network: "grpc"},
			},
			want:    []string{"transport=grpc"},
			notWant: []string{"grpc-service-name=", "alpn=", "over-tls=true"},
		},
		{
			name: "vmess alpn only with tls",
			proxy: model.Proxy{
				Host: "va.example", Port: 443, Scheme: model.SchemeVMess, Password: "id", Name: "VA",
				Transport: &model.Transport{Network: "tcp", ALPN: []string{"h2"}},
			},
			notWant: []string{"alpn="},
		},
		{
			name: "trojan grpc+alpn",
			proxy: model.Proxy{
				Host: "tg.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw", Name: "TG",
				Transport: &model.Transport{Network: "grpc", SNI: "s.example", ALPN: []string{"h2"}, GRPCService: "gun"},
			},
			want: []string{"transport=grpc", "grpc-service-name=gun", "alpn=h2", "tls-name=s.example"},
		},
		{
			name: "trojan alpn no grpc",
			proxy: model.Proxy{
				Host: "ta.example", Port: 443, Scheme: model.SchemeTrojan, Password: "pw", Name: "TA",
				Transport: &model.Transport{SNI: "s.example", ALPN: []string{"h2"}},
			},
			want:    []string{"alpn=h2", "tls-name=s.example"},
			notWant: []string{"transport=grpc"},
		},
		{
			name: "socks5 over tls with sni",
			proxy: model.Proxy{
				Host: "st.example", Port: 1080, Scheme: model.SchemeSocks5, Name: "ST",
				Transport: &model.Transport{TLS: true, SNI: "s.example"},
			},
			want: []string{"over-tls=true", "tls-name=s.example"},
		},
		{
			name: "socks5 no tls bare",
			proxy: model.Proxy{
				Host: "sb.example", Port: 1080, Scheme: model.SchemeSocks5, Name: "SB",
				Transport: &model.Transport{SNI: "s.example"},
			},
			want:    []string{"over-tls=false"},
			notWant: []string{"tls-name=s.example"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := string(Loon([]model.Proxy{tc.proxy}))
			for _, w := range tc.want {
				assert.Contains(t, out, w)
			}
			for _, nw := range tc.notWant {
				assert.NotContains(t, out, nw)
			}
		})
	}
}

// TestQuantumultNoALPNgrpc documents the QuantumultX limitation: its
// server_local syntax has no ALPN or gRPC fields, so those transport attrs are
// dropped (the vmess line still emits its base + ws/tls fields).
func TestQuantumultNoALPNgrpc(t *testing.T) {
	p := model.Proxy{
		Host: "g.example", Port: 443, Scheme: model.SchemeVMess, Password: "id", Name: "G",
		Transport: &model.Transport{Network: "grpc", TLS: true, SNI: "s.example",
			ALPN: []string{"h2"}, GRPCService: "v2ray-tls"},
	}
	out := string(Quantumult([]model.Proxy{p}))
	// TLS path still emits over-tls/tls-host; gRPC service-name and ALPN are
	// not expressible and are dropped.
	assert.Contains(t, out, "over-tls=true")
	assert.Contains(t, out, "tls-host=s.example")
	assert.NotContains(t, out, "grpc-service-name=")
	assert.NotContains(t, out, "alpn=")
}
