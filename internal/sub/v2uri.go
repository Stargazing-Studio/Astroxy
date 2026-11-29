// Package sub generates proxy subscriptions from the verified pool: a v2ray
// base64 subscription (one URI per line, base64-encoded) and the individual
// share-link URIs for every supported protocol. It is the inverse of
// internal/source/v2base64: a node imported from a Clash/v2 source round-trips
// back into a URI a v2ray client (Nekobox, v2rayN, …) can consume directly.
//
// The URI builders are pure functions of model.Proxy and never touch the store.
// They re-emit transport metadata (ws/grpc/tls/sni/alpn/reality/obfs) so a node
// fetched from a Clash source survives the subscription round-trip with its
// transport intact — the same fidelity internal/clash provides for Clash output.
package sub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// V2Base64 returns the v2ray-style base64 subscription: all URIs joined by
// newlines, then base64(standard)-encoded. v2ray clients fetch this as a single
// blob and decode it into a node list. An empty input yields an empty (but still
// base64-valid) string so the endpoint always serves a parseable payload.
func V2Base64(ps []model.Proxy) []byte {
	// Build the URI list, then base64-encode the whole blob.
	var b strings.Builder
	for _, p := range ps {
		if u, ok := URI(p); ok {
			b.WriteString(u)
			b.WriteByte('\n')
		}
	}
	return []byte(base64.StdEncoding.EncodeToString([]byte(b.String())))
}

// Plain returns the share-link URIs, one per line, NOT base64-encoded. Some
// clients accept this format directly; it is also useful for debugging.
func Plain(ps []model.Proxy) []byte {
	var b strings.Builder
	for _, p := range ps {
		if u, ok := URI(p); ok {
			b.WriteString(u)
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

// URI builds the share-link URI for a single proxy in its protocol's canonical
// v2ray form. Returns ok=false for schemes we don't emit (so the caller skips
// them rather than producing a garbage line). HTTP/HTTPS/SOCKS5/SOCKS4 use the
// plain scheme://[user:pass@]host:port form; ss/vmess/trojan/vless/tuic/hy2/
// anytls re-emit their full transport metadata.
func URI(p model.Proxy) (string, bool) {
	if len(p.Relays) > 0 {
		return "", false
	}
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5, model.SchemeSocks4:
		return httpURI(p), true
	case model.SchemeSS:
		return ssURI(p), true
	case model.SchemeVMess:
		return vmessURI(p), true
	case model.SchemeTrojan:
		return trojanURI(p), true
	case model.SchemeVLESS:
		return vlessURI(p), true
	case model.SchemeTUIC:
		return tuicURI(p), true
	case model.SchemeHysteria2:
		return hy2URI(p), true
	case model.SchemeAnyTLS:
		return anytlsURI(p), true
	default:
		return "", false
	}
}

// httpURI builds scheme://[user:pass@]host:port. The fragment carries the node
// name when set so clients label the entry. When the password is set without a
// username (some HTTP proxies authenticate with a single secret), the password
// is emitted as the sole userinfo component so it is not silently dropped.
func httpURI(p model.Proxy) string {
	scheme := p.Scheme
	if scheme == "" {
		scheme = "http"
	}
	u := &url.URL{Scheme: scheme, Host: net.JoinHostPort(p.Host, strconv.Itoa(p.Port)), Fragment: nodeFragment(p)}
	switch {
	case p.Username != "":
		if p.Password != "" {
			u.User = url.UserPassword(p.Username, p.Password)
		} else {
			u.User = url.User(p.Username)
		}
	case p.Password != "":
		u.User = url.UserPassword("", p.Password)
	}
	return u.String()
}

// ssURI builds ss://base64(method:password)@host:port?plugin=...#name, the
// SIP003 share-link form. When the proxy carries a Transport (parsed from a
// Clash/v2 source) its cipher + plugin-opts are re-emitted. A nil Transport
// (a manually-created SS node with only user:pass) is tolerated: the cipher
// defaults to aes-256-gcm and no plugin is emitted, so the builder never
// panics on a hand-built Proxy.
func ssURI(p model.Proxy) string {
	var cipher string
	if t := p.Transport; t != nil {
		cipher = t.Cipher
	}
	if cipher == "" {
		cipher = "aes-256-gcm"
	}
	userinfo := cipher + ":" + p.Password
	enc := base64.RawStdEncoding.EncodeToString([]byte(userinfo))
	var b strings.Builder
	b.WriteString("ss://")
	b.WriteString(enc)
	b.WriteByte('@')
	b.WriteString(p.Host)
	b.WriteByte(':')
	b.WriteString(strconv.Itoa(p.Port))
	if t := p.Transport; t != nil && t.Plugin != "" {
		b.WriteString("?plugin=")
		b.WriteString(url.QueryEscape(t.Plugin))
		if t.PluginOpts != nil {
			keys := make([]string, 0, len(t.PluginOpts))
			for k := range t.PluginOpts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := t.PluginOpts[k]
				b.WriteString("%3B") // ";" separating SIP003 opts, already-encoded
				b.WriteString(url.QueryEscape(k))
				b.WriteString("%3D")
				b.WriteString(url.QueryEscape(fmt.Sprint(v)))
			}
		}
	}
	if name := nodeFragment(p); name != "" {
		b.WriteByte('#')
		b.WriteString(url.PathEscape(name))
	}
	return b.String()
}

// trojanURI builds trojan://password@host:port?sni=...&allowInsecure=...&alpn=...
// &type=...&path=...&host=...&serviceName=...#name. The query re-emits the
// trojan-go transport knobs (type=ws/grpc, path, host, serviceName) so a node
// fetched from a Clash/v2 source round-trips back into a URI the source parser
// (parseTrojan) reads back with its transport intact. Before this the builder
// only carried sni/allowInsecure/alpn, so a ws/grpc trojan lost its transport
// on the subscription round-trip.
func trojanURI(p model.Proxy) string {
	u := &url.URL{
		Scheme: "trojan",
		Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
		User:   url.User(p.Password),
	}
	q := url.Values{}
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			q.Set("sni", t.SNI)
		}
		if t.SkipCert {
			q.Set("allowInsecure", "1")
		}
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
		// trojan-go transport knobs — mirror parseTrojan's reader so the
		// ws/grpc trojan survives the subscription round-trip.
		if t.Network != "" {
			q.Set("type", t.Network)
		}
		if t.WSPath != "" && q.Get("path") == "" {
			q.Set("path", t.WSPath)
		}
		if h, ok := t.WSHeaders["Host"]; ok && h != "" && q.Get("host") == "" {
			q.Set("host", h)
		}
		if t.GRPCService != "" {
			q.Set("serviceName", t.GRPCService)
		}
	}
	u.RawQuery = q.Encode()
	u.Fragment = nodeFragment(p)
	return u.String()
}

// vmessURI builds vmess://base64(json), the v2rayN share-link form. The JSON
// carries add/port/id/net/tls/sni/host/path/scy so a ws/grpc + tls vmess node
// round-trips with its transport.
func vmessURI(p model.Proxy) string {
	m := map[string]any{
		"add":  p.Host,
		"port": p.Port,
		"id":   p.Password,
		"aid":  "0",
		"net":  "ws",
		"v":    "2",
		"ps":   nodeFragment(p),
	}
	if t := p.Transport; t != nil {
		if t.Network != "" {
			m["net"] = t.Network
		}
		if t.TLS {
			m["tls"] = "tls"
		}
		if t.SNI != "" {
			m["sni"] = t.SNI
		}
		if t.WSPath != "" {
			m["path"] = t.WSPath
		}
		if h, ok := t.WSHeaders["Host"]; ok && h != "" {
			m["host"] = h
		}
		if t.GRPCService != "" {
			m["path"] = t.GRPCService
		}
		if t.Cipher != "" {
			m["scy"] = t.Cipher
		}
	}
	body, _ := json.Marshal(m)
	return "vmess://" + base64.StdEncoding.EncodeToString(body)
}

// vlessURI builds vless://uuid@host:port?type=...&security=...&sni=...&fp=...
// &pbk=...&sid=...&spx=...&alpn=...&path=...&host=...&serviceName=...#name.
// Reality nodes emit security=reality + pbk/sid/spx.
func vlessURI(p model.Proxy) string {
	u := &url.URL{
		Scheme: "vless",
		Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
		User:   url.User(p.Password), // uuid
	}
	q := url.Values{}
	if t := p.Transport; t != nil {
		if t.Encryption != "" {
			q.Set("encryption", t.Encryption)
		}
		for _, field := range []string{"path", "host", "mode"} {
			if value, ok := t.XHTTPOpts[field].(string); ok && value != "" {
				q.Set(field, value)
			}
		}
		if extra, ok := t.XHTTPOpts["extra"]; ok {
			if encoded, err := json.Marshal(extra); err == nil {
				q.Set("extra", string(encoded))
			}
		}
		if t.Network != "" {
			q.Set("type", t.Network)
		}
		if t.Flow != "" {
			q.Set("flow", t.Flow)
		}
		if t.PublicKey != "" {
			q.Set("security", "reality")
			q.Set("pbk", t.PublicKey)
			if t.ShortID != "" {
				q.Set("sid", t.ShortID)
			}
			if t.SPX != "" {
				q.Set("spx", t.SPX)
			}
		} else if t.TLS {
			q.Set("security", "tls")
		}
		if t.SNI != "" {
			q.Set("sni", t.SNI)
		}
		if t.Fingerprint != "" {
			q.Set("fp", t.Fingerprint)
		}
		if t.SkipCert {
			q.Set("allowInsecure", "1")
		}
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
		if t.WSPath != "" && q.Get("path") == "" {
			q.Set("path", t.WSPath)
		}
		if h, ok := t.WSHeaders["Host"]; ok && h != "" && q.Get("host") == "" {
			q.Set("host", h)
		}
		if t.GRPCService != "" {
			q.Set("serviceName", t.GRPCService)
		}
	}
	u.RawQuery = q.Encode()
	u.Fragment = nodeFragment(p)
	return u.String()
}

// tuicURI builds tuic://uuid:password@host:port?sni=...&allowInsecure=...&alpn=...#name.
func tuicURI(p model.Proxy) string {
	u := &url.URL{
		Scheme: "tuic",
		Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
		User:   url.UserPassword(p.Password, p.Username),
	}
	q := url.Values{}
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			q.Set("sni", t.SNI)
		}
		if t.SkipCert {
			q.Set("allowInsecure", "1")
		}
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
	}
	u.RawQuery = q.Encode()
	u.Fragment = nodeFragment(p)
	return u.String()
}

// hy2URI builds hysteria2://password@host:port/?sni=...&insecure=...&obfs=...
// &obfs-password=...&up=...&down=...&alpn=...#name.
func hy2URI(p model.Proxy) string {
	u := &url.URL{
		Scheme: "hysteria2",
		Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
		User:   url.User(p.Password),
	}
	q := url.Values{}
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			q.Set("sni", t.SNI)
		}
		if t.SkipCert {
			q.Set("insecure", "1")
		}
		if t.Obfs != "" {
			q.Set("obfs", t.Obfs)
		}
		if t.ObfsPassword != "" {
			q.Set("obfs-password", t.ObfsPassword)
		}
		if t.Up != "" {
			q.Set("up", t.Up)
		}
		if t.Down != "" {
			q.Set("down", t.Down)
		}
		if t.Ports != "" {
			q.Set("ports", t.Ports)
		}
		if t.FastOpen {
			q.Set("fast-open", "1")
		}
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
	}
	u.RawQuery = q.Encode()
	u.Fragment = nodeFragment(p)
	return u.String()
}

// anytlsURI builds anytls://password@host:port/?sni=...&insecure=...&clientid=...&alpn=...#name.
func anytlsURI(p model.Proxy) string {
	u := &url.URL{
		Scheme: "anytls",
		Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
		User:   url.User(p.Password),
	}
	q := url.Values{}
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			q.Set("sni", t.SNI)
		}
		if t.SkipCert {
			q.Set("insecure", "1")
		}
		if t.ClientID != "" {
			q.Set("clientid", t.ClientID)
		}
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
	}
	u.RawQuery = q.Encode()
	u.Fragment = nodeFragment(p)
	return u.String()
}

// nodeFragment returns the node name used as the URI fragment (client label).
// It prefers the stored Name, then the original Raw line, then falls back to
// "" so no fragment is emitted for unnamed nodes.
func nodeFragment(p model.Proxy) string {
	if p.Name != "" {
		return p.Name
	}
	if p.Raw != "" {
		return p.Raw
	}
	return ""
}
