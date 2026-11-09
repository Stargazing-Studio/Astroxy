// Package clash generates Clash/Mihomo-compatible subscription YAML from a
// set of verified proxies. It produces one proxy entry per node and a set of
// proxy-groups: a `select` group per country, a `url-test` group per speed tier,
// and composite selectors ("ALL", "by-country", "by-tier") that aggregate the
// per-dimension groups.
//
// Generate is a pure function of its inputs; it performs no I/O and is safe to
// call concurrently. The output is valid YAML that round-trips through the same
// yaml.v3 decoder used by the source parsers.
package clash

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// Options tunes the generated subscription. The zero value is usable and
// produces a minimal, valid config.
type Options struct {
	// Name is the human title of the subscription (written to a comment header
	// and the `name` field of composite groups). Empty is fine.
	Name string
	// OnlyAlive, when non-nil, controls whether dead proxies are skipped. The
	// zero value defaults to true (skip dead); set to false to include them.
	OnlyAlive *bool
	// OnlyActive, when non-nil, controls whether nodes whose lifecycle status
	// is disabled or blacklisted are skipped. The zero value defaults to true
	// (skip them), matching /api/sub and /api/distribute; set to false to emit
	// them anyway (the subscription endpoints' include_inactive=true escape
	// hatch). This is independent of OnlyAlive: an Alive node can still be
	// excluded from distribution by its lifecycle status.
	OnlyActive *bool
	// URLTestURL is the target used by url-test groups. Defaults to a sensible
	// speed-test endpoint when empty.
	URLTestURL string
	// URLTestIntervalS is the re-test interval for url-test groups. Defaults to
	// defaultURLTestIntervalS when zero.
	URLTestIntervalS int
}

const (
	// defaultURLTestURL is the default endpoint url-test groups probe. It is
	// Google's connectivity-check path, which returns 204 on success — the de
	// facto Clash/Mihomo speed-test target.
	defaultURLTestURL = "http://www.gstatic.com/generate_204"
	// defaultURLTestIntervalS is the default url-test re-test interval.
	defaultURLTestIntervalS = 300
	// defaultSSCipher is the fallback ss cipher when neither the transport nor
	// the Raw "name|cipher" convention supplies one.
	defaultSSCipher = "aes-256-gcm"
	// nilVMessUUID is the placeholder UUID emitted for vmess nodes whose source
	// had no uuid (Clash requires the field to be present and well-formed).
	nilVMessUUID = "00000000-0000-0000-0000-000000000000"
)

// node is a single proxy entry as emitted to the YAML `proxies` section. The
// fields are a tagged superset across all supported schemes; yaml.v3 drops the
// zero value of `omitempty`-tagged fields so each scheme only emits the keys it
// needs.
type node struct {
	Name           string         `yaml:"name"`
	Type           string         `yaml:"type"`
	Server         string         `yaml:"server"`
	Port           int            `yaml:"port"`
	Username       string         `yaml:"username,omitempty"`
	Password       string         `yaml:"password,omitempty"`
	Cipher         string         `yaml:"cipher,omitempty"`
	UUID           string         `yaml:"uuid,omitempty"`
	AlterID        int            `yaml:"alterId,omitempty"`
	Network        string         `yaml:"network,omitempty"`
	WSOpts         *wsOpts        `yaml:"ws-opts,omitempty"`
	GRPCOpts       *grpcOpts      `yaml:"grpc-opts,omitempty"`
	Plugin         string         `yaml:"plugin,omitempty"`
	PluginOpts     map[string]any `yaml:"plugin-opts,omitempty"`
	HTTPOpts       map[string]any `yaml:"http-opts,omitempty"`
	H2Opts         map[string]any `yaml:"h2-opts,omitempty"`
	TLS            bool           `yaml:"tls,omitempty"`
	SkipCertVerify bool           `yaml:"skip-cert-verify,omitempty"`
	SNI            string         `yaml:"servername,omitempty"`
	SNIClash       string         `yaml:"sni,omitempty"`
	ALPN           []string       `yaml:"alpn,omitempty"`

	// Hysteria 2 (hy2) keys. up/down are bandwidth hints, obfs/obfs-password
	// the salamander obfuscation, ports the optional port-hopping range.
	Up           string `yaml:"up,omitempty"`
	Down         string `yaml:"down,omitempty"`
	Obfs         string `yaml:"obfs,omitempty"`
	ObfsPassword string `yaml:"obfs-password,omitempty"`
	Ports        string `yaml:"ports,omitempty"`
	FastOpen     bool   `yaml:"fast-open,omitempty"`

	// anyTLS keys. client-id / idle-sessions.
	ClientID     string `yaml:"client-id,omitempty"`
	IdleSessions int    `yaml:"idle-sessions,omitempty"`

	// VLESS / reality keys. Flow is the XTLS/reality flow (vision); UUID lives in
	// the shared UUID field (reused for vmess/vless). Network opts (ws-opts /
	// grpc-opts) reuse the vmess fields above. Reality fields: reality-opts
	// (public-key / short-id / spider-x) and client-fingerprint.
	Flow              string         `yaml:"flow,omitempty"`
	ClientFingerprint string         `yaml:"client-fingerprint,omitempty"`
	RealityOpts       map[string]any `yaml:"reality-opts,omitempty"`

	// TUIC keys. UUID/Password map to the shared fields; congestion-control and
	// alpn (alpn is shared). udp-relay-mode / reduce-rtt are optional.
	CongestionControl string `yaml:"congestion-controller,omitempty"`
	UDPRelayMode      string `yaml:"udp-relay-mode,omitempty"`
}

// wsOpts carries the ws transport options used by vmess.
type wsOpts struct {
	Path    string            `yaml:"path,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
}

// grpcOpts carries the grpc transport options used by vmess.
type grpcOpts struct {
	ServiceName string `yaml:"grpc-service-name,omitempty"`
}

// group is a proxy-group entry.
type group struct {
	Name     string   `yaml:"name"`
	Type     string   `yaml:"type"`
	Proxies  []string `yaml:"proxies,omitempty"`
	URL      string   `yaml:"url,omitempty"`
	Interval int      `yaml:"interval,omitempty"`
}

// clashConfig is the top-level Clash YAML document.
type clashConfig struct {
	Proxies []node  `yaml:"proxies"`
	Groups  []group `yaml:"proxy-groups"`
}

// Generate builds a Clash subscription from the given proxies and options.
// It returns YAML bytes. An empty input yields a valid (but empty) config so
// callers can always serve a parseable document.
func Generate(proxies []model.Proxy, opts Options) ([]byte, error) {
	if opts.URLTestURL == "" {
		opts.URLTestURL = defaultURLTestURL
	}
	if opts.URLTestIntervalS <= 0 {
		opts.URLTestIntervalS = defaultURLTestIntervalS
	}
	onlyAlive := true
	if opts.OnlyAlive != nil {
		onlyAlive = *opts.OnlyAlive
	}
	onlyActive := true
	if opts.OnlyActive != nil {
		onlyActive = *opts.OnlyActive
	}

	cfg := clashConfig{}
	type entry struct {
		n   node
		cc  string
		lat int
	}
	entries := make([]entry, 0, len(proxies))
	for i := range proxies {
		p := proxies[i]
		if onlyAlive && !p.Alive {
			continue
		}
		if onlyActive && (p.Status == model.StatusDisabled || p.Status == model.StatusBlacklisted) {
			continue
		}
		n, ok := buildNode(p, i)
		if !ok {
			continue
		}
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		entries = append(entries, entry{n, c, p.LatencyMs})
	}
	// Deduplicate node names so the YAML proxies section has no duplicate keys.
	// Subscriptions often reuse labels, so collisions are common. When a name
	// is already taken, append "-2", "-3", etc. until unique.
	seen := map[string]bool{"ALL": true, "by-country": true, "by-tier": true, "DIRECT": true, "REJECT": true}
	for _, e := range entries {
		seen["country-"+e.cc] = true
		seen["tier-"+model.SpeedTier(e.lat)] = true
	}
	for i := range entries {
		base := entries[i].n.Name
		name := base
		for seq := 2; seen[name]; seq++ {
			name = fmt.Sprintf("%s-%d", base, seq)
		}
		entries[i].n.Name = name
		seen[name] = true
	}
	// Stable ordering of proxies by name keeps the output deterministic.
	sort.Slice(entries, func(i, j int) bool { return entries[i].n.Name < entries[j].n.Name })
	names := make([]string, 0, len(entries))
	countries := make([]string, 0, len(entries))
	latencies := make([]int, 0, len(entries))
	for _, e := range entries {
		cfg.Proxies = append(cfg.Proxies, e.n)
		names = append(names, e.n.Name)
		countries = append(countries, e.cc)
		latencies = append(latencies, e.lat)
	}

	cfg.Groups = buildGroups(cfg.Proxies, names, countries, latencies, opts)

	// Marshal then re-decode to guarantee the output is parseable by yaml.v3
	// (this catches any structural mistake early). We return the marshalled
	// bytes, prefixed with a small header comment when a name is set.
	out, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("clash marshal: %w", err)
	}
	if err := yaml.Unmarshal(out, &clashConfig{}); err != nil {
		return nil, fmt.Errorf("clash roundtrip: %w", err)
	}

	var buf bytes.Buffer
	if opts.Name != "" {
		fmt.Fprintf(&buf, "# %s\n", opts.Name)
	}
	buf.Write(out)
	return buf.Bytes(), nil
}

// Renderable reports whether p has a Clash proxy representation — the exact
// scheme set buildNode emits. Socks4 returns false (Clash/Mihomo has no socks4
// proxy type) and so does any unknown scheme. Callers that report a node count
// or traffic total alongside the rendered body (subscription-userinfo) must
// filter the node set through this predicate, otherwise the reported numbers
// cover nodes that never appear in the body.
func Renderable(p model.Proxy) bool {
	_, ok := buildNode(p, 0)
	return ok
}

// buildNode converts a proxy to a YAML node, returning ok=false for schemes we
// don't yet emit (so they are silently dropped rather than producing invalid
// YAML).
func buildNode(p model.Proxy, idx int) (node, bool) {
	n := node{
		Name:   nodeName(p),
		Server: p.Host,
		Port:   p.Port,
	}
	switch p.Scheme {
	case model.SchemeHTTP:
		n.Type = "http"
		n.Username = p.Username
		n.Password = p.Password
	case model.SchemeHTTPS:
		n.Type = "http"
		n.Username = p.Username
		n.Password = p.Password
		n.TLS = true
	case model.SchemeSocks5:
		n.Type = "socks5"
		n.Username = p.Username
		n.Password = p.Password
	// Clash/Mihomo does not support SOCKS4 as a proxy type. Skip these nodes
	// so the generated YAML never emits an invalid type key.
	case model.SchemeSocks4:
		return node{}, false
	case model.SchemeSS:
		n.Type = "ss"
		n.Cipher = ssCipher(p)
		n.Password = p.Password
		if t := p.Transport; t != nil {
			if t.Plugin != "" {
				n.Plugin = t.Plugin
			}
			if t.PluginOpts != nil {
				n.PluginOpts = t.PluginOpts
			}
		}
	case model.SchemeVMess:
		n.Type = "vmess"
		applyVMess(&n, p)
	case model.SchemeTrojan:
		n.Type = "trojan"
		n.Password = p.Password
		n.SNI = p.Host
		applyTrojan(&n, p)
	case model.SchemeHysteria2:
		n.Type = "hysteria2"
		n.Password = p.Password
		applyHy2(&n, p)
	case model.SchemeAnyTLS:
		n.Type = "anytls"
		n.Password = p.Password
		applyAnyTLS(&n, p)
	case model.SchemeVLESS:
		n.Type = "vless"
		n.UUID = p.Password
		applyVLESS(&n, p)
	case model.SchemeTUIC:
		n.Type = "tuic"
		n.UUID = p.Password
		// TUIC v5 carries both a uuid and a password: the uuid maps to Password
		// (the shared credential channel) and the tuic password maps to Username
		// (so it round-trips through the source parsers). The clash YAML emits
		// both as top-level uuid + password fields, so re-emit the password here
		// rather than losing it. applyTUIC only handles transport (sni/alpn/...).
		n.Password = p.Username
		applyTUIC(&n, p)
	default:
		return node{}, false
	}
	return n, true
}

// applyTrojan re-emits the trojan transport: sni, skip-cert-verify, alpn, and
// the optional network/ws-opts/grpc-opts that trojan can carry (trojan-go /
// trojan over websocket / grpc). The `servername` key (SNI field) is used for
// the SNI; when Transport.SNI is set it overrides the Host default. The password
// and server/port are set by buildNode.
func applyTrojan(n *node, p model.Proxy) {
	t := p.Transport
	if t == nil {
		return
	}
	if t.SNI != "" {
		n.SNI = t.SNI
	}
	n.SkipCertVerify = t.SkipCert
	if len(t.ALPN) > 0 {
		n.ALPN = t.ALPN
	}
	if t.Network != "" {
		n.Network = t.Network
	}
	switch t.Network {
	case "ws":
		n.WSOpts = &wsOpts{Path: t.WSPath, Headers: t.WSHeaders}
		if t.WSPath == "" && len(t.WSHeaders) == 0 {
			n.WSOpts.Path = "/"
		}
	case "grpc":
		n.GRPCOpts = &grpcOpts{ServiceName: t.GRPCService}
	}
}

// applyHy2 re-emits the Hysteria 2 transport: sni, skip-cert-verify, alpn, the
// up/down bandwidth hints, salamander obfs/obfs-password, the optional port
// range, and fast-open. All are optional and omitted when unset.
func applyHy2(n *node, p model.Proxy) {
	t := p.Transport
	if t == nil {
		return
	}
	if t.SNI != "" {
		n.SNIClash = t.SNI
	}
	n.SkipCertVerify = t.SkipCert
	if len(t.ALPN) > 0 {
		n.ALPN = t.ALPN
	}
	if t.Up != "" {
		n.Up = t.Up
	}
	if t.Down != "" {
		n.Down = t.Down
	}
	if t.Obfs != "" {
		n.Obfs = t.Obfs
	}
	if t.ObfsPassword != "" {
		n.ObfsPassword = t.ObfsPassword
	}
	if t.Ports != "" {
		n.Ports = t.Ports
	}
	if t.FastOpen {
		n.FastOpen = true
	}
}

// applyAnyTLS re-emits the anyTLS transport: sni, skip-cert-verify, alpn, the
// optional client-id and idle-sessions pool size.
func applyAnyTLS(n *node, p model.Proxy) {
	t := p.Transport
	if t == nil {
		return
	}
	if t.SNI != "" {
		n.SNIClash = t.SNI
	}
	n.SkipCertVerify = t.SkipCert
	if len(t.ALPN) > 0 {
		n.ALPN = t.ALPN
	}
	if t.ClientID != "" {
		n.ClientID = t.ClientID
	}
	if t.IdleSessions > 0 {
		n.IdleSessions = t.IdleSessions
	}
}

// applyVLESS re-emits the vless transport: network, ws-opts, grpc-opts, tls,
// sni, skip-cert-verify, alpn, the XTLS/reality flow, and the reality block
// (public-key / short-id / spider-x + client-fingerprint). Without a Transport
// we emit a minimal tls vless over tcp.
func applyVLESS(n *node, p model.Proxy) {
	t := p.Transport
	if t == nil {
		n.Network = "tcp"
		n.TLS = true
		return
	}
	if t.Network != "" {
		n.Network = t.Network
	} else {
		n.Network = "tcp"
	}
	n.TLS = t.TLS
	if t.Flow != "" {
		n.Flow = t.Flow
	}
	// vless uses the `sni` key (like hy2/anytls/tuic), not trojan's `servername`.
	if t.SNI != "" {
		n.SNIClash = t.SNI
	}
	n.SkipCertVerify = t.SkipCert
	if len(t.ALPN) > 0 {
		n.ALPN = t.ALPN
	}
	switch t.Network {
	case "ws", "":
		n.WSOpts = &wsOpts{Path: t.WSPath, Headers: t.WSHeaders}
		if t.WSPath == "" && len(t.WSHeaders) == 0 {
			n.WSOpts.Path = "/"
		}
	case "grpc":
		n.GRPCOpts = &grpcOpts{ServiceName: t.GRPCService}
	}
	// reality block: only emit when a public key is present (the defining field).
	if t.PublicKey != "" {
		n.RealityOpts = map[string]any{
			"public-key": t.PublicKey,
		}
		if t.ShortID != "" {
			n.RealityOpts["short-id"] = t.ShortID
		}
		if t.SPX != "" {
			n.RealityOpts["spider-x"] = t.SPX
		}
	}
	if t.Fingerprint != "" {
		n.ClientFingerprint = t.Fingerprint
	}
	if t.HTTPOpts != nil {
		n.HTTPOpts = t.HTTPOpts
	}
	if t.H2Opts != nil {
		n.H2Opts = t.H2Opts
	}
}

// applyTUIC re-emits the tuic transport: sni, skip-cert-verify, alpn, congestion
// control, and udp-relay-mode. The uuid + password travel in the shared UUID /
// Password fields set by buildNode.
func applyTUIC(n *node, p model.Proxy) {
	t := p.Transport
	if t == nil {
		return
	}
	if t.SNI != "" {
		n.SNIClash = t.SNI
	}
	n.SkipCertVerify = t.SkipCert
	if len(t.ALPN) > 0 {
		n.ALPN = t.ALPN
	}
}

// nodeName produces a stable, human-readable node name combining the scheme,
// country and host:port. When the source recorded an original subscription
// name in Raw, it is preferred so subscriptions stay readable.
func nodeName(p model.Proxy) string {
	if p.Raw != "" {
		return p.Raw
	}
	var b strings.Builder
	b.WriteString(p.Scheme)
	if p.Country != "" {
		b.WriteString("-")
		b.WriteString(strings.ToLower(p.Country))
	}
	b.WriteString("-")
	b.WriteString(p.Host)
	b.WriteString(":")
	b.WriteString(strconv.Itoa(p.Port))
	return b.String()
}

// ssCipher returns the ss cipher. When the proxy carries a Transport (parsed
// from a Clash/v2base64 source), that cipher wins. Otherwise we fall back to
// the legacy "name|cipher" Raw convention, defaulting to defaultSSCipher.
func ssCipher(p model.Proxy) string {
	if t := p.Transport; t != nil && t.Cipher != "" {
		return t.Cipher
	}
	if i := strings.LastIndex(p.Raw, "|"); i >= 0 {
		return p.Raw[i+1:]
	}
	return defaultSSCipher
}

// applyVMess populates vmess-specific transport fields. When the proxy carries
// a Transport (parsed from a Clash/v2base64 source), we re-emit it faithfully:
// network, ws-opts (path + headers), grpc-opts, tls, sni, skip-cert-verify,
// http-opts and h2-opts. Without a Transport we fall back to a minimal ws
// transport (switching to grpc when the Raw tag signals it) so the output is
// always valid vmess YAML.
func applyVMess(n *node, p model.Proxy) {
	n.UUID = p.Password
	if n.UUID == "" {
		n.UUID = nilVMessUUID
	}
	n.AlterID = 0
	t := p.Transport
	if t == nil {
		n.Network = "ws"
		n.WSOpts = &wsOpts{Path: "/"}
		if strings.Contains(p.Raw, "grpc") {
			n.Network = "grpc"
			n.WSOpts = nil
			n.GRPCOpts = &grpcOpts{ServiceName: ""}
		}
		return
	}
	if t.Network != "" {
		n.Network = t.Network
	} else {
		n.Network = "ws"
	}
	n.TLS = t.TLS
	n.SkipCertVerify = t.SkipCert
	n.SNI = t.SNI
	switch t.Network {
	case "ws", "":
		n.WSOpts = &wsOpts{Path: t.WSPath, Headers: t.WSHeaders}
		if t.WSPath == "" && len(t.WSHeaders) == 0 {
			n.WSOpts.Path = "/"
		}
	case "grpc":
		n.GRPCOpts = &grpcOpts{ServiceName: t.GRPCService}
	}
	if t.HTTPOpts != nil {
		n.HTTPOpts = t.HTTPOpts
	}
	if t.H2Opts != nil {
		n.H2Opts = t.H2Opts
	}
}

// buildGroups assembles the proxy-groups: one select group per country, one
// url-test group per speed tier, plus the ALL / by-country / by-tier composites.
// countries[i] is the country code of proxies[i] and latencies[i] its measured
// latency (kept parallel so the groups don't have to parse it back out of the
// node name). Each tier group only contains nodes whose latency falls into that
// tier, so a url-test group selects among peers of comparable speed.
func buildGroups(proxies []node, allNames []string, countries []string, latencies []int, opts Options) []group {
	byCountry := map[string][]string{}
	for i, n := range proxies {
		c := "unknown"
		if i < len(countries) && countries[i] != "" {
			c = countries[i]
		}
		byCountry[c] = append(byCountry[c], n.Name)
	}
	// Partition nodes into speed tiers by measured latency. Each tier group
	// only contains the nodes that belong to that tier, so a url-test group
	// selects among peers of comparable speed rather than across all nodes.
	byTier := map[string][]string{}
	for i, name := range allNames {
		lat := 0
		if i < len(latencies) {
			lat = latencies[i]
		}
		tier := model.SpeedTier(lat)
		byTier[tier] = append(byTier[tier], name)
	}

	var groups []group

	// ALL selector.
	groups = append(groups, group{Name: "ALL", Type: "select", Proxies: append([]string{}, allNames...)})

	// Per-country select groups (sorted for determinism).
	countryKeys := make([]string, 0, len(byCountry))
	for c := range byCountry {
		countryKeys = append(countryKeys, c)
	}
	sort.Strings(countryKeys)
	var countryGroupNames []string
	for _, c := range countryKeys {
		gn := "country-" + c
		countryGroupNames = append(countryGroupNames, gn)
		groups = append(groups, group{Name: gn, Type: "select", Proxies: byCountry[c]})
	}

	// Per-tier url-test groups (sorted).
	tiers := []string{model.TierUltraFast, model.TierFast, model.TierMedium, model.TierSlow, model.TierAuto}
	var tierGroupNames []string
	for _, t := range tiers {
		if len(byTier[t]) == 0 {
			continue
		}
		gn := "tier-" + t
		tierGroupNames = append(tierGroupNames, gn)
		groups = append(groups, group{
			Name:     gn,
			Type:     "url-test",
			Proxies:  byTier[t],
			URL:      opts.URLTestURL,
			Interval: opts.URLTestIntervalS,
		})
	}

	// Composite selectors aggregating the dimension groups.
	if len(countryGroupNames) > 0 {
		groups = append(groups, group{Name: "by-country", Type: "select", Proxies: countryGroupNames})
	}
	if len(tierGroupNames) > 0 {
		groups = append(groups, group{Name: "by-tier", Type: "select", Proxies: tierGroupNames})
	}

	return groups
}
