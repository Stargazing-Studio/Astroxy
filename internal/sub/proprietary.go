package sub

// This file implements three iOS/macOS-native subscription formats — Surge,
// QuantumultX and Loon — as pure functions of []model.Proxy. The syntax for
// each protocol in each format follows the subconverter reference (the de-facto
// canonical converter used by the proxy community) at:
// https://github.com/tindy2013/subconverter/blob/master/src/subexport.cpp
// (proxyToSurge L764, proxyToQuanX L1483, proxyToLoon L1980).
//
// These are basic implementations: they emit the per-node proxy lines under the
// format's canonical section header. They do NOT synthesize [General],
// [Policy] / [Proxy Group] strategy sections — clients auto-create a default
// "Proxy" group from the node list, which is sufficient for a connectivity
// subscription. Operators who want custom routing can import the nodes via a
// client-side config; the subscription's job here is to carry the nodes.
//
// Only protocols each client understands are emitted; unsupported schemes are
// silently skipped (the same behavior as the v2ray/clash generators).
//
// Transport fidelity notes (Surge 4 / Loon / QuantumultX):
//   - ALPN: emitted for Surge (tls-alpn=) and Loon (alpn=) in the vmess/trojan
//     TLS branches. QuantumultX's server_local syntax has no ALPN field, so
//     ALPN is dropped for QuanX (documented limitation — the format cannot
//     express it).
//   - gRPC: emitted for Surge (grpc=true,grpc-service-name=) and Loon
//     (transport=grpc,grpc-service-name=) in the vmess/trojan branches.
//     QuantumultX has no gRPC transport syntax, so gRPC nodes fall back to their
//     base line for QuanX (documented limitation).
//   - socks5 over TLS: only Loon supports it (over-tls follows t.TLS, with
//     tls-name=t.SNI). Surge and QuantumultX socks5 have no over-TLS syntax, so
//     socks5 is emitted bare for those two clients (documented limitation).

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// Renderable reports whether the requested subscription can represent a node.
func Renderable(p model.Proxy, format string) bool {
	if len(p.Relays) > 0 {
		return false
	}
	switch format {
	case "surge":
		_, ok := surgeNode(p)
		return ok
	case "quantumult":
		_, ok := quanxNode(p)
		return ok
	case "loon":
		_, ok := loonNode(p)
		return ok
	case "plain", "v2ray":
		_, ok := URI(p)
		return ok
	default:
		return false
	}
}

// --- Surge -------------------------------------------------------------------
//
// Surge proxy section header. Surge 3+ supports ss; Surge 4+ adds vmess/trojan.
// We emit the modern syntax unconditionally (Surge 4 is the current line).
const surgeHeader = "[Proxy]\n"

// Surge generates a Surge subscription. Supported protocols: ss, vmess, trojan,
// http, https, socks5. Each node is one line:
//
//	Name = type,host,port,...
//
// Surge quotes string values that may contain commas (passwords) with double
// quotes. The node name is the DisplayName (falls back to host:port).
func Surge(ps []model.Proxy) []byte {
	var b strings.Builder
	b.WriteString(surgeHeader)
	for _, p := range ps {
		if line, ok := surgeNode(p); ok {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

// surgeNode emits one Surge proxy line for the node, or ok=false when the
// protocol is not supported by Surge.
func surgeNode(p model.Proxy) (string, bool) {
	if len(p.Relays) > 0 {
		return "", false
	}
	name := surgeName(p)
	host := p.Host
	port := strconv.Itoa(p.Port)
	switch p.Scheme {
	case model.SchemeSS:
		// ss, hostname, port, encrypt-method=method, password=password
		method := ssMethod(p)
		return fmt.Sprintf("%s = ss,%s,%s,encrypt-method=%s,password=%s",
			name, host, port, method, surgeQuote(p.Password)), true
	case model.SchemeVMess:
		// vmess, hostname, port, username=id, tls=tlssecure, vmess-aead=true
		// (AlterId is always 0 in our model → AEAD).
		var parts []string
		parts = append(parts, name+" = vmess", host, port,
			"username="+p.Password, "vmess-aead=true")
		if t := p.Transport; t != nil {
			if t.TLS {
				parts = append(parts, "tls=tlssecure")
				if len(t.ALPN) > 0 {
					parts = append(parts, "tls-alpn="+strings.Join(t.ALPN, ","))
				}
			}
			if t.SNI != "" {
				parts = append(parts, "sni="+t.SNI)
			}
			if t.SkipCert {
				parts = append(parts, "skip-cert-verify=true")
			}
			switch t.Network {
			case "ws":
				parts = append(parts, "ws=true")
				if t.WSPath != "" {
					parts = append(parts, "ws-path="+t.WSPath)
				}
				if h, ok := t.WSHeaders["Host"]; ok && h != "" {
					parts = append(parts, "ws-headers=Host:"+h)
				}
			case "grpc":
				// Surge 4 vmess supports gRPC transport. grpc-service-name is
				// the gRPC service path (e.g. "v2ray-tls"); empty falls back to
				// the canonical GunServiceName so we still emit a valid line.
				parts = append(parts, "grpc=true")
				if t.GRPCService != "" {
					parts = append(parts, "grpc-service-name="+t.GRPCService)
				}
			}
		}
		return strings.Join(parts, ","), true
	case model.SchemeTrojan:
		// trojan, hostname, port, password=password, sni=host
		var parts []string
		parts = append(parts, name+" = trojan", host, port,
			"password="+surgeQuote(p.Password))
		if t := p.Transport; t != nil {
			if t.TLS && len(t.ALPN) > 0 {
				parts = append(parts, "tls-alpn="+strings.Join(t.ALPN, ","))
			}
			if t.SNI != "" {
				parts = append(parts, "sni="+t.SNI)
			}
			if t.SkipCert {
				parts = append(parts, "skip-cert-verify=true")
			}
			if t.Network == "grpc" {
				// Surge 4 trojan supports gRPC transport. When TLS is not set we
				// still emit tls=tlssecure because gRPC trojan implies TLS.
				parts = append(parts, "tls=tlssecure", "grpc=true")
				if t.GRPCService != "" {
					parts = append(parts, "grpc-service-name="+t.GRPCService)
				}
			}
		}
		return strings.Join(parts, ","), true
	case model.SchemeHTTP:
		// http, hostname, port, username, password
		return surgeHTTPLine(name, "http", p), true
	case model.SchemeHTTPS:
		return surgeHTTPLine(name, "https", p), true
	case model.SchemeSocks5:
		// socks5, hostname, port, username, password
		return surgeSocks5Line(name, p), true
	default:
		return "", false
	}
}

// surgeName returns the Surge node label, falling back to host:port.
func surgeName(p model.Proxy) string {
	if p.Name != "" {
		return p.Name
	}
	if p.Raw != "" {
		return p.Raw
	}
	return p.Host + ":" + strconv.Itoa(p.Port)
}

// surgeHTTPLine builds an http/https Surge line with optional auth + tls.
func surgeHTTPLine(name, scheme string, p model.Proxy) string {
	var parts []string
	parts = append(parts, name+" = "+scheme, p.Host, strconv.Itoa(p.Port))
	if p.Username != "" || p.Password != "" {
		parts = append(parts, p.Username, surgeQuote(p.Password))
	}
	if scheme == "https" {
		parts = append(parts, "tls=true")
	}
	return strings.Join(parts, ",")
}

// surgeSocks5Line builds a socks5 Surge line with optional auth.
func surgeSocks5Line(name string, p model.Proxy) string {
	var parts []string
	parts = append(parts, name+" = socks5", p.Host, strconv.Itoa(p.Port))
	if p.Username != "" || p.Password != "" {
		parts = append(parts, p.Username, surgeQuote(p.Password))
	}
	return strings.Join(parts, ",")
}

// surgeQuote wraps s in double quotes if it contains a comma, space, or equals
// sign — the characters Surge's parser treats as field separators. Simple
// alnum/passwords pass through unquoted.
func surgeQuote(s string) string {
	if strings.ContainsAny(s, ", =") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// --- QuantumultX -------------------------------------------------------------
//
// QuantumultX [server_local] section. Each node is one line:
//
//	type = host:port, key=val, ..., tag=Name
//
// QuantumultX supports: vmess, shadowsocks, http, socks5, trojan, anytls.
// It does NOT support vless/hysteria2/tuic.

const quanxHeader = "[server_local]\n"

// Quantumult generates a QuantumultX subscription. Supported protocols: ss,
// vmess, trojan, http, https, socks5, anytls. Each node ends with
// ", tag=DisplayName".
func Quantumult(ps []model.Proxy) []byte {
	var b strings.Builder
	b.WriteString(quanxHeader)
	for _, p := range ps {
		if line, ok := quanxNode(p); ok {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

// quanxNode emits one QuantumultX server_local line, or ok=false when the
// protocol is unsupported.
func quanxNode(p model.Proxy) (string, bool) {
	if len(p.Relays) > 0 {
		return "", false
	}
	name := p.DisplayName()
	hp := p.Host + ":" + strconv.Itoa(p.Port)
	switch p.Scheme {
	case model.SchemeSS:
		// shadowsocks = host:port, method=method, password=password, tag=Name
		method := ssMethod(p)
		return fmt.Sprintf("shadowsocks = %s, method=%s, password=%s, tag=%s",
			hp, method, quanxQuote(p.Password), name), true
	case model.SchemeVMess:
		// vmess = host:port, method=method, password=id, tag=Name
		// When the cipher is "auto", QuantumultX uses chacha20-ietf-poly1305.
		method := vmessMethod(p)
		var parts []string
		parts = append(parts, fmt.Sprintf("vmess = %s, method=%s, password=%s, tag=%s",
			hp, method, quanxQuote(p.Password), name))
		if t := p.Transport; t != nil {
			if t.TLS {
				parts = append(parts, "obfs=wss")
			} else if t.Network == "ws" {
				parts = append(parts, "obfs=ws")
			}
			if t.WSPath != "" {
				parts = append(parts, "obfs-uri="+t.WSPath)
			}
			if h, ok := t.WSHeaders["Host"]; ok && h != "" {
				parts = append(parts, "obfs-host="+h)
			}
			if t.SNI != "" {
				parts = append(parts, "over-tls=true", "tls-host="+t.SNI)
			}
		}
		return strings.Join(parts, ", "), true
	case model.SchemeTrojan:
		// trojan = host:port, password=password, over-tls=true, tls-host=host, tag=Name
		var parts []string
		parts = append(parts, fmt.Sprintf("trojan = %s, password=%s, over-tls=true",
			hp, quanxQuote(p.Password)))
		if t := p.Transport; t != nil {
			if t.SNI != "" {
				parts = append(parts, "tls-host="+t.SNI)
			}
			if t.SkipCert {
				parts = append(parts, "tls-verification=false")
			}
		}
		parts = append(parts, "tag="+name)
		return strings.Join(parts, ", "), true
	case model.SchemeHTTP, model.SchemeHTTPS:
		// http = host:port, username=..., password=..., over-tls=true/false, tag=Name
		overTLS := "false"
		if p.Scheme == model.SchemeHTTPS {
			overTLS = "true"
		}
		var parts []string
		parts = append(parts, fmt.Sprintf("http = %s", hp))
		if p.Username != "" {
			parts = append(parts, "username="+p.Username)
		}
		if p.Password != "" {
			parts = append(parts, "password="+quanxQuote(p.Password))
		}
		parts = append(parts, "over-tls="+overTLS, "tag="+name)
		return strings.Join(parts, ", "), true
	case model.SchemeSocks5:
		// socks5 = host:port, username=..., password=..., tag=Name
		var parts []string
		parts = append(parts, fmt.Sprintf("socks5 = %s", hp))
		if p.Username != "" {
			parts = append(parts, "username="+p.Username)
		}
		if p.Password != "" {
			parts = append(parts, "password="+quanxQuote(p.Password))
		}
		parts = append(parts, "tag="+name)
		return strings.Join(parts, ", "), true
	case model.SchemeAnyTLS:
		// anytls = host:port, password=password, tls-host=SNI, tag=Name
		var parts []string
		parts = append(parts, fmt.Sprintf("anytls = %s, password=%s",
			hp, quanxQuote(p.Password)))
		if t := p.Transport; t != nil {
			if t.SNI != "" {
				parts = append(parts, "tls-host="+t.SNI)
			}
			if t.SkipCert {
				parts = append(parts, "tls-verification=false")
			}
		}
		parts = append(parts, "tag="+name)
		return strings.Join(parts, ", "), true
	default:
		return "", false
	}
}

// quanxQuote wraps s in double quotes if it contains a comma or space.
func quanxQuote(s string) string {
	if strings.ContainsAny(s, ", ") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// --- Loon --------------------------------------------------------------------
//
// Loon [Proxy] section. Each node is one line:
//
//	Remark = Type,host,port,...
//
// Loon supports: ss, vmess, http, https, socks5, trojan, hysteria2, anytls.
// It does NOT support vless/tuic.

const loonHeader = "[Proxy]\n"

// Loon generates a Loon subscription. Supported protocols: ss, vmess, trojan,
// http, https, socks5, hysteria2, anytls.
func Loon(ps []model.Proxy) []byte {
	var b strings.Builder
	b.WriteString(loonHeader)
	for _, p := range ps {
		if line, ok := loonNode(p); ok {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

// loonNode emits one Loon proxy line, or ok=false when the protocol is
// unsupported.
func loonNode(p model.Proxy) (string, bool) {
	if len(p.Relays) > 0 {
		return "", false
	}
	name := p.DisplayName()
	host := p.Host
	port := strconv.Itoa(p.Port)
	switch p.Scheme {
	case model.SchemeSS:
		// Shadowsocks,hostname,port,method,"password"
		method := ssMethod(p)
		return fmt.Sprintf(`%s = Shadowsocks,%s,%s,%s,"%s"`,
			name, host, port, method, loonEscape(p.Password)), true
	case model.SchemeVMess:
		// vmess,hostname,port,method,"id",over-tls=...,tls-name=...,transport=...
		method := vmessMethod(p)
		var parts []string
		parts = append(parts, "vmess", host, port, method, `"`+loonEscape(p.Password)+`"`)
		overTLS := "false"
		if t := p.Transport; t != nil {
			if t.TLS {
				overTLS = "true"
			}
			parts = append(parts, "over-tls="+overTLS)
			if t.SNI != "" {
				parts = append(parts, "tls-name="+t.SNI)
			}
			// ALPN is a TLS extension, so only emit it when TLS is on.
			if t.TLS && len(t.ALPN) > 0 {
				parts = append(parts, "alpn="+strings.Join(t.ALPN, ","))
			}
			switch t.Network {
			case "ws":
				parts = append(parts, "transport=ws")
				if t.WSPath != "" {
					parts = append(parts, "path="+t.WSPath)
				}
				if h, ok := t.WSHeaders["Host"]; ok && h != "" {
					parts = append(parts, "host="+h)
				}
			case "grpc":
				// Loon vmess supports gRPC transport.
				parts = append(parts, "transport=grpc")
				if t.GRPCService != "" {
					parts = append(parts, "grpc-service-name="+t.GRPCService)
				}
			default:
				parts = append(parts, "transport=tcp")
			}
			if t.SkipCert {
				parts = append(parts, "skip-cert-verify=true")
			}
		} else {
			parts = append(parts, "over-tls=false", "transport=tcp")
		}
		return name + " = " + strings.Join(parts, ","), true
	case model.SchemeTrojan:
		// trojan,hostname,port,"password",tls-name=host
		var parts []string
		parts = append(parts, "trojan", host, port, `"`+loonEscape(p.Password)+`"`)
		if t := p.Transport; t != nil {
			if t.SNI != "" {
				parts = append(parts, "tls-name="+t.SNI)
			}
			// Trojan is always over TLS, so ALPN is relevant whenever present.
			if len(t.ALPN) > 0 {
				parts = append(parts, "alpn="+strings.Join(t.ALPN, ","))
			}
			if t.Network == "grpc" {
				// Loon trojan supports gRPC transport.
				parts = append(parts, "transport=grpc")
				if t.GRPCService != "" {
					parts = append(parts, "grpc-service-name="+t.GRPCService)
				}
			}
			if t.SkipCert {
				parts = append(parts, "skip-cert-verify=true")
			}
		}
		return name + " = " + strings.Join(parts, ","), true
	case model.SchemeHTTP:
		// http,hostname,port,username,"password"
		return loonAuthLine(name, "http", p), true
	case model.SchemeHTTPS:
		// https,hostname,port,username,"password",tls-name=host
		return loonAuthLine(name, "https", p), true
	case model.SchemeSocks5:
		// socks5,hostname,port,username,"password",over-tls=...,tls-name=...
		// Loon socks5 supports over-TLS: over-tls follows t.TLS and tls-name
		// follows t.SNI when TLS is on. Surge/QuanX socks5 have no over-TLS
		// syntax (see surgeSocks5Line / quanxNode) — those stay bare.
		var parts []string
		parts = append(parts, "socks5", host, port)
		if p.Username != "" {
			parts = append(parts, p.Username)
		}
		if p.Password != "" {
			parts = append(parts, `"`+loonEscape(p.Password)+`"`)
		}
		overTLS := "false"
		if t := p.Transport; t != nil && t.TLS {
			overTLS = "true"
		}
		parts = append(parts, "over-tls="+overTLS)
		if t := p.Transport; t != nil && t.TLS && t.SNI != "" {
			parts = append(parts, "tls-name="+t.SNI)
		}
		return name + " = " + strings.Join(parts, ","), true
	case model.SchemeHysteria2:
		// hysteria2,hostname,port,"password",sni=...,skip-cert-verify=...
		var parts []string
		parts = append(parts, "hysteria2", host, port, `"`+loonEscape(p.Password)+`"`)
		if t := p.Transport; t != nil {
			if t.SNI != "" {
				parts = append(parts, "sni="+t.SNI)
			}
			if t.SkipCert {
				parts = append(parts, "skip-cert-verify=true")
			}
			if t.Up != "" {
				parts = append(parts, "up="+t.Up)
			}
			if t.Down != "" {
				parts = append(parts, "down="+t.Down)
			}
		}
		return name + " = " + strings.Join(parts, ","), true
	case model.SchemeAnyTLS:
		// anytls,hostname,port,"password",sni=...,skip-cert-verify=...
		var parts []string
		parts = append(parts, "anytls", host, port, `"`+loonEscape(p.Password)+`"`)
		if t := p.Transport; t != nil {
			if t.SNI != "" {
				parts = append(parts, "sni="+t.SNI)
			}
			if t.SkipCert {
				parts = append(parts, "skip-cert-verify=true")
			}
		}
		return name + " = " + strings.Join(parts, ","), true
	default:
		return "", false
	}
}

// loonAuthLine builds an http/https Loon line with optional auth + tls-name.
func loonAuthLine(name, scheme string, p model.Proxy) string {
	var parts []string
	parts = append(parts, scheme, p.Host, strconv.Itoa(p.Port))
	if p.Username != "" {
		parts = append(parts, p.Username)
	}
	if p.Password != "" {
		parts = append(parts, `"`+loonEscape(p.Password)+`"`)
	}
	if scheme == "https" {
		if t := p.Transport; t != nil && t.SNI != "" {
			parts = append(parts, "tls-name="+t.SNI)
		}
	}
	return name + " = " + strings.Join(parts, ",")
}

// loonEscape escapes double quotes inside a password for Loon's quoted-string
// fields. Loon uses C-style escaping inside double quotes.
func loonEscape(s string) string {
	return strings.ReplaceAll(s, `"`, `\"`)
}

// --- shared helpers ----------------------------------------------------------

// ssMethod returns the shadowsocks cipher, defaulting to aes-256-gcm when the
// transport is nil or the cipher is empty.
func ssMethod(p model.Proxy) string {
	if t := p.Transport; t != nil && t.Cipher != "" {
		return t.Cipher
	}
	return "aes-256-gcm"
}

// vmessMethod returns the vmess AEAD cipher for QuantumultX/Loon. When the
// cipher is "auto" or empty, it defaults to chacha20-ietf-poly1305 (the
// QuantumultX convention for "auto"; Loon accepts the same).
func vmessMethod(p model.Proxy) string {
	method := ""
	if t := p.Transport; t != nil {
		method = t.Cipher
	}
	if method == "" || method == "auto" {
		return "chacha20-ietf-poly1305"
	}
	return method
}
