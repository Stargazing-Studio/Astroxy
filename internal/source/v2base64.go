package source

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// V2Base64 decodes a base64-encoded subscription blob (one URI per line) and
// extracts SS / VMess / Trojan nodes. The VMess URI uses base64-JSON; SS and
// Trojan use userinfo@host:port.
type V2Base64 struct {
	Name_   string
	URL     string
	Scheme  string
	Fetcher Fetcher
}

// Name returns the configured source name.
func (s *V2Base64) Name() string { return s.Name_ }

// Fetch downloads and decodes the subscription blob.
func (s *V2Base64) Fetch(ctx context.Context) ([]model.RawProxy, error) {
	if s.Fetcher == nil {
		return nil, ErrNoFetcher
	}
	body, err := s.Fetcher.Fetch(ctx, s.URL)
	if err != nil {
		return nil, err
	}
	return ParseV2Base64(body, s.Name_)
}

// ParseV2Base64 is the pure decoder shared with tests. It accepts the raw
// (possibly base64-encoded) subscription body.
func ParseV2Base64(body []byte, sourceName string) ([]model.RawProxy, error) {
	decoded, err := decodeBase64(body)
	if err != nil {
		// Some subscriptions are already plaintext URI lines; fall back.
		decoded = body
	}
	var out []model.RawProxy
	for _, line := range strings.Split(string(decoded), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if rp, ok := parseV2URI(line); ok {
			out = append(out, rp)
		}
	}
	return out, nil
}

// decodeBase64 tries standard and URL-safe base64, possibly with line breaks.
// It returns the original body unchanged if decoding fails.
func decodeBase64(body []byte) ([]byte, error) {
	// Strip whitespace/newlines that often wrap subscription payloads.
	clean := make([]byte, 0, len(body))
	for _, b := range body {
		if b == '\n' || b == '\r' || b == ' ' || b == '\t' {
			continue
		}
		clean = append(clean, b)
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if out, err := enc.DecodeString(string(clean)); err == nil {
			return out, nil
		}
	}
	return nil, fmt.Errorf("not base64")
}

// parseV2URI parses a single ss://, vmess://, trojan://, vless://, tuic://,
// hysteria2:// / hy2:// or anytls:// URI.
func parseV2URI(uri string) (model.RawProxy, bool) {
	switch {
	case strings.HasPrefix(uri, "http://"), strings.HasPrefix(uri, "https://"),
		strings.HasPrefix(uri, "socks4://"), strings.HasPrefix(uri, "socks5://"):
		return parseProxyURI(uri)
	case strings.HasPrefix(uri, "ss://"):
		return parseSS(uri)
	case strings.HasPrefix(uri, "vmess://"):
		return parseVmess(uri)
	case strings.HasPrefix(uri, "trojan://"):
		return parseTrojan(uri)
	case strings.HasPrefix(uri, "vless://"):
		return parseVless(uri)
	case strings.HasPrefix(uri, "tuic://"):
		return parseTuic(uri)
	case strings.HasPrefix(uri, "hysteria2://"), strings.HasPrefix(uri, "hy2://"):
		return parseHy2(uri)
	case strings.HasPrefix(uri, "anytls://"):
		return parseAnyTLS(uri)
	default:
		return model.RawProxy{}, false
	}
}

func parseProxyURI(raw string) (model.RawProxy, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return model.RawProxy{}, false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return model.RawProxy{}, false
	}
	p := model.RawProxy{Host: u.Hostname(), Port: port, Scheme: u.Scheme, Raw: u.Fragment}
	if u.User != nil {
		p.Username = u.User.Username()
		p.Password, _ = u.User.Password()
	}
	return p, true
}

// parseSS handles the two common SS encodings:
//
//	ss://base64(method:password)@host:port#name
//	ss://method:password@host:port#name
//
// An optional ?plugin=... query carries the SIP003 plugin (obfs-local, v2ray-plugin, ...)
// and its options; we capture them so the Clash builder can re-emit plugin-opts.
func parseSS(uri string) (model.RawProxy, bool) {
	body := strings.TrimPrefix(uri, "ss://")
	// Capture the #fragment (node name) before stripping it — the fragment is
	// the human label subscription clients display, so it becomes Raw (mirroring
	// clashyaml where Raw = name). url.PathEscape decodes the percent-encoded
	// form url.Parse would produce, without pulling the whole URL machinery in.
	name := fragmentFromURI(uri)
	// Strip fragment (#name).
	if idx := strings.Index(body, "#"); idx >= 0 {
		body = body[:idx]
	}
	// Pull the query string off before splitting userinfo/host so we can read
	// plugin=... without the base64 userinfo decoder tripping over the "?".
	var query string
	if idx := strings.Index(body, "?"); idx >= 0 {
		query = body[idx+1:]
		body = body[:idx]
	}
	if at := strings.LastIndex(body, "@"); at >= 0 {
		userinfo := body[:at]
		hostport := body[at+1:]
		host, port, err := splitHostPort(hostport)
		if err != nil {
			return model.RawProxy{}, false
		}
		p, _ := strconv.Atoi(port)
		if p <= 0 {
			return model.RawProxy{}, false
		}
		method, password := decodeSSUserinfo(userinfo)
		t := &model.Transport{Cipher: method}
		if query != "" {
			applySSPluginQuery(t, query)
		}
		return model.RawProxy{
			Host:      host,
			Port:      p,
			Scheme:    model.SchemeSS,
			Password:  password,
			Raw:       name,
			Transport: t,
		}, true
	}
	return model.RawProxy{}, false
}

// fragmentFromURI extracts the #fragment (node name) from a share-link URI,
// URL-decoding it the way url.Parse would (so %20 → space, + is literal in a
// fragment). Returns "" when there is no fragment. The fragment is the canonical
// node label every v2ray/clash subscription carries, so it becomes Raw.
func fragmentFromURI(uri string) string {
	idx := strings.Index(uri, "#")
	if idx < 0 {
		return ""
	}
	frag := uri[idx+1:]
	// The fragment ends at the start of a query ("?") if the URI is unusual, but
	// v2ray share-links never put a query after the fragment — still, guard.
	if q := strings.Index(frag, "?"); q >= 0 {
		frag = frag[:q]
	}
	dec, err := url.PathUnescape(frag)
	if err != nil {
		return frag // fall back to the raw form; never lose the name entirely
	}
	return dec
}

// fallbackName produces a "scheme-host:port" node label for v2ray share-links
// that carry no #fragment. It keeps the node readable in subscription output
// instead of leaving it anonymous (which would make clash emit an auto-name).
func fallbackName(scheme, host string, port int) string {
	return scheme + "-" + host + ":" + strconv.Itoa(port)
}

// applySSPluginQuery parses a SIP003 ?plugin=... query into the Transport's
// Plugin + PluginOpts. The plugin value is URL-encoded "name;opt=val;opt=val".
func applySSPluginQuery(t *model.Transport, query string) {
	vals, err := url.ParseQuery(query)
	if err != nil {
		return
	}
	plug := vals.Get("plugin")
	if plug == "" {
		return
	}
	parts := strings.SplitN(plug, ";", 2)
	t.Plugin = parts[0]
	if len(parts) == 2 {
		t.PluginOpts = make(map[string]any)
		for _, kv := range strings.Split(parts[1], ";") {
			if eq := strings.Index(kv, "="); eq > 0 {
				t.PluginOpts[kv[:eq]] = kv[eq+1:]
			}
		}
	}
}

// decodeSSUserinfo decodes the userinfo of an ss:// URL. The userinfo is either
// plain "method:password" or base64("method:password").
func decodeSSUserinfo(ui string) (method, password string) {
	if dec, err := base64.RawStdEncoding.DecodeString(ui); err == nil {
		ui = string(dec)
	} else if dec, err := base64.StdEncoding.DecodeString(ui); err == nil {
		ui = string(dec)
	}
	if idx := strings.Index(ui, ":"); idx >= 0 {
		return ui[:idx], ui[idx+1:]
	}
	return ui, ""
}

// parseTrojan parses trojan://password@host:port?params#name URI. The port is
// optional and defaults to 443 (the conventional trojan port), matching hy2/vless/anytls/tuic
// which all default to 443 when the authority omits a port. The query string
// carries sni/insecure/alpn and the trojan-go transport knobs (type=ws/grpc,
// path, host, serviceName) so the node round-trips into Clash YAML with its
// transport intact.
func parseTrojan(uri string) (model.RawProxy, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Host == "" {
		return model.RawProxy{}, false
	}
	host, port := hostPortOrDefault(u.Host, 443)
	if host == "" {
		return model.RawProxy{}, false
	}
	t := &model.Transport{}
	q := u.Query()
	if v := q.Get("sni"); v != "" {
		t.SNI = v
	} else if v := q.Get("peer"); v != "" {
		t.SNI = v
	}
	if v := q.Get("allowInsecure"); v == "1" || v == "true" {
		t.SkipCert = true
	}
	if v := q.Get("type"); v != "" {
		t.Network = v
	}
	if v := q.Get("path"); v != "" {
		t.WSPath = v
	}
	if v := q.Get("host"); v != "" {
		if t.WSHeaders == nil {
			t.WSHeaders = map[string]string{}
		}
		t.WSHeaders["Host"] = v
	}
	if v := q.Get("serviceName"); v != "" {
		t.GRPCService = v
	}
	if v := q.Get("alpn"); v != "" {
		t.ALPN = strings.Split(v, ",")
	}
	return model.RawProxy{
		Host:      host,
		Port:      port,
		Scheme:    model.SchemeTrojan,
		Password:  u.User.Username(),
		Raw:       nameOrFallback(u.Fragment, model.SchemeTrojan, host, port),
		Transport: t,
	}, true
}

// parseHy2 parses hysteria2:// / hy2://password@host:port/?params#name URIs.
// The password travels in the userinfo; query carries sni/insecure/obfs/
// obfs-password/alpn/up/down/ports/fast-open. See the Hysteria 2 URI scheme.
func parseHy2(uri string) (model.RawProxy, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Host == "" {
		return model.RawProxy{}, false
	}
	host, port := hostPortOrDefault(u.Host, 443)
	if host == "" {
		return model.RawProxy{}, false
	}
	t := &model.Transport{}
	q := u.Query()
	if v := q.Get("sni"); v != "" {
		t.SNI = v
	}
	if v := q.Get("insecure"); v == "1" || v == "true" {
		t.SkipCert = true
	}
	if v := q.Get("obfs"); v != "" {
		t.Obfs = v
	}
	if v := q.Get("obfs-password"); v != "" {
		t.ObfsPassword = v
	}
	if v := q.Get("up"); v != "" {
		t.Up = v
	}
	if v := q.Get("down"); v != "" {
		t.Down = v
	}
	if v := q.Get("ports"); v != "" {
		t.Ports = v
	}
	if v := q.Get("fast-open"); v == "1" || v == "true" {
		t.FastOpen = true
	}
	if alpn := q.Get("alpn"); alpn != "" {
		t.ALPN = strings.Split(alpn, ",")
	}
	return model.RawProxy{
		Host:      host,
		Port:      port,
		Scheme:    model.SchemeHysteria2,
		Password:  u.User.Username(),
		Raw:       nameOrFallback(u.Fragment, model.SchemeHysteria2, host, port),
		Transport: t,
	}, true
}

// nameOrFallback returns the fragment if non-empty, otherwise a "scheme-host:port"
// fallback so v2ray nodes without a #fragment still get a readable name. This
// keeps the M3 fix consistent across the url.Parse-based parsers (trojan/hy2/
// anytls/vless/tuic) without duplicating the fallback logic.
func nameOrFallback(fragment, scheme, host string, port int) string {
	if fragment != "" {
		return fragment
	}
	return fallbackName(scheme, host, port)
}

// parseAnyTLS parses anytls://password@host:port/?params#name URIs. The password
// (auth) is in the userinfo; query carries sni/insecure/alpn/clientid.
func parseAnyTLS(uri string) (model.RawProxy, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Host == "" {
		return model.RawProxy{}, false
	}
	host, port := hostPortOrDefault(u.Host, 443)
	if host == "" {
		return model.RawProxy{}, false
	}
	t := &model.Transport{}
	q := u.Query()
	if v := q.Get("sni"); v != "" {
		t.SNI = v
	}
	if v := q.Get("insecure"); v == "1" || v == "true" {
		t.SkipCert = true
	}
	if v := q.Get("clientid"); v != "" {
		t.ClientID = v
	}
	if alpn := q.Get("alpn"); alpn != "" {
		t.ALPN = strings.Split(alpn, ",")
	}
	return model.RawProxy{
		Host:      host,
		Port:      port,
		Scheme:    model.SchemeAnyTLS,
		Password:  u.User.Username(),
		Raw:       nameOrFallback(u.Fragment, model.SchemeAnyTLS, host, port),
		Transport: t,
	}, true
}

// parseVless parses vless://uuid@host:port/?params#name URIs. The uuid is in the
// userinfo; the query carries type (network: ws/grpc/tcp), flow (vision),
// security (tls/reality/none), sni, fp (client-fingerprint), pbk (reality public
// key), sid (reality short-id), spx (reality spider-x), alpn, host/path/headers
// (for ws), and allowInsecure. See the v2rayN vless share-link convention.
func parseVless(uri string) (model.RawProxy, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Host == "" {
		return model.RawProxy{}, false
	}
	host, port := hostPortOrDefault(u.Host, 443)
	if host == "" {
		return model.RawProxy{}, false
	}
	t := &model.Transport{}
	q := u.Query()
	t.Encryption = q.Get("encryption")
	if t.Encryption == "none" {
		t.Encryption = ""
	}
	if q.Get("type") == "xhttp" || q.Get("type") == "splithttp" {
		t.XHTTPOpts = map[string]any{"path": q.Get("path"), "host": q.Get("host")}
		if mode := q.Get("mode"); mode != "" {
			t.XHTTPOpts["mode"] = mode
		}
		if extra := q.Get("extra"); extra != "" {
			var opts map[string]any
			if jsonUnmarshal([]byte(extra), &opts) != nil {
				return model.RawProxy{}, false
			}
			t.XHTTPOpts["extra"] = opts
		}
	}
	if v := q.Get("type"); v != "" {
		t.Network = v
	}
	if v := q.Get("flow"); v != "" {
		t.Flow = v
	}
	if v := q.Get("security"); v != "" {
		// reality implies tls; we record the reality knobs explicitly.
		t.TLS = v == "tls" || v == "reality"
	}
	if v := q.Get("sni"); v != "" {
		t.SNI = v
	} else if v := q.Get("peer"); v != "" {
		t.SNI = v
	}
	if v := q.Get("fp"); v != "" {
		t.Fingerprint = v
	}
	if v := q.Get("pbk"); v != "" {
		t.PublicKey = v
	}
	if v := q.Get("sid"); v != "" {
		t.ShortID = v
	}
	if v := q.Get("spx"); v != "" {
		t.SPX = v
	}
	if v := q.Get("allowInsecure"); v == "1" || v == "true" {
		t.SkipCert = true
	}
	if v := q.Get("alpn"); v != "" {
		t.ALPN = strings.Split(v, ",")
	}
	// ws transport fields.
	if v := q.Get("path"); v != "" {
		t.WSPath = v
	}
	if v := q.Get("host"); v != "" {
		if t.WSHeaders == nil {
			t.WSHeaders = map[string]string{}
		}
		t.WSHeaders["Host"] = v
	}
	if v := q.Get("serviceName"); v != "" {
		t.GRPCService = v
	}
	return model.RawProxy{
		Host:      host,
		Port:      port,
		Scheme:    model.SchemeVLESS,
		Password:  u.User.Username(), // vless uuid
		Raw:       nameOrFallback(u.Fragment, model.SchemeVLESS, host, port),
		Transport: t,
	}, true
}

// parseTuic parses tuic://uuid:password@host:port/?params#name URIs (the TUIC v5
// share-link convention). The token-based form (tuic://token@host:port) folds the
// token into Password. Query carries sni, allowInsecure, alpn, and congestion
// control. TUIC is QUIC-based and is import/dedup-only here (no in-process probe,
// same as hy2) pending a permissive QUIC stack.
func parseTuic(uri string) (model.RawProxy, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Host == "" {
		return model.RawProxy{}, false
	}
	host, port := hostPortOrDefault(u.Host, 443)
	if host == "" {
		return model.RawProxy{}, false
	}
	t := &model.Transport{}
	q := u.Query()
	if v := q.Get("sni"); v != "" {
		t.SNI = v
	}
	if v := q.Get("allowInsecure"); v == "1" || v == "true" {
		t.SkipCert = true
	}
	if v := q.Get("alpn"); v != "" {
		t.ALPN = strings.Split(v, ",")
	}
	// uuid:password → Password holds the uuid; Username holds the password so both
	// round-trip. Token form: Password holds the token.
	user := u.User.Username()
	pw, hasPw := u.User.Password()
	if hasPw {
		t.ClientID = pw // reuse clientID slot for the tuic password (not clash-exact)
	}
	return model.RawProxy{
		Host:      host,
		Port:      port,
		Scheme:    model.SchemeTUIC,
		Password:  user,
		Username:  pw,
		Raw:       nameOrFallback(u.Fragment, model.SchemeTUIC, host, port),
		Transport: t,
	}, true
}

// hostPortOrDefault splits a "host:port" authority, falling back to defPort when
// no port is present (hy2/anytls URIs commonly omit the port). It returns an
// empty host on a malformed authority.
func hostPortOrDefault(authority string, defPort int) (string, int) {
	host, portStr, err := splitHostPort(authority)
	if err != nil {
		// No colon -> the whole authority is the host; use the default port.
		h := strings.TrimSpace(authority)
		if h == "" {
			return "", 0
		}
		return h, defPort
	}
	port, _ := strconv.Atoi(portStr)
	if port <= 0 {
		port = defPort
	}
	return host, port
}

// parseVmess parses vmess://base64(json) URIs. It captures the full transport
// (network, ws path/host headers, grpc service, tls, sni, cipher) into
// rp.Transport so the Clash builder can re-emit the node faithfully.
func parseVmess(uri string) (model.RawProxy, bool) {
	body := strings.TrimPrefix(uri, "vmess://")
	if idx := strings.Index(body, "#"); idx >= 0 {
		body = body[:idx]
	}
	dec, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		dec, err = base64.RawStdEncoding.DecodeString(body)
		if err != nil {
			return model.RawProxy{}, false
		}
	}
	var v map[string]any
	if err := jsonUnmarshal(dec, &v); err != nil {
		return model.RawProxy{}, false
	}
	host, _ := v["add"].(string)
	port := toInt(v["port"])
	if host == "" || port <= 0 {
		return model.RawProxy{}, false
	}
	t := &model.Transport{}
	if n, ok := v["net"].(string); ok {
		t.Network = n
	}
	// vmess JSON uses "tls": "" or "tls": "tls"; treat truthy non-empty as on.
	if tls, ok := v["tls"].(string); ok {
		t.TLS = strings.EqualFold(tls, "tls")
	} else if tls, ok := v["tls"].(bool); ok {
		t.TLS = tls
	}
	if sni, ok := v["sni"].(string); ok && sni != "" {
		t.SNI = sni
	} else if h, ok := v["host"].(string); ok && h != "" {
		t.SNI = h
	}
	if path, ok := v["path"].(string); ok {
		t.WSPath = path
	}
	if host2, ok := v["host"].(string); ok && host2 != "" {
		if t.WSHeaders == nil {
			t.WSHeaders = map[string]string{}
		}
		t.WSHeaders["Host"] = host2
	}
	if scy, ok := v["scy"].(string); ok && scy != "" {
		t.Cipher = scy
	}
	if t.Network == "grpc" {
		t.GRPCService = t.WSPath
	}
	// The vmess JSON "ps" field carries the node name (the label v2rayN displays
	// in its node list). It is the vmess equivalent of a v2ray share-link
	// #fragment, so it becomes Raw — mirroring clashyaml where Raw = name. Fall
	// back to "vmess-host:port" when absent so the node is never anonymous.
	name := asString(v["ps"])
	if name == "" {
		name = fallbackName(model.SchemeVMess, host, port)
	}
	return model.RawProxy{
		Host:      host,
		Port:      port,
		Scheme:    model.SchemeVMess,
		Password:  asString(v["id"]),
		Raw:       name,
		Transport: t,
	}, true
}
