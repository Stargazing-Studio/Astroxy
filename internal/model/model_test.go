package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestSpeedTier verifies the latency → tier mapping for every documented band,
// including the unmeasured fallback.
func TestSpeedTier(t *testing.T) {
	cases := []struct {
		name    string
		latency int
		want    string
	}{
		{"unmeasured zero", 0, TierAuto},
		{"negative unmeasured", -5, TierAuto},
		{"ultrafast boundary low", 1, TierUltraFast},
		{"ultrafast boundary high", 199, TierUltraFast},
		{"fast boundary low", 200, TierFast},
		{"fast boundary high", 499, TierFast},
		{"medium boundary low", 500, TierMedium},
		{"medium boundary high", 1499, TierMedium},
		{"slow boundary low", 1500, TierSlow},
		{"slow very high", 9999, TierSlow},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SpeedTier(tc.latency))
		})
	}
}

// TestProxyIDStable verifies that the same (host, port, scheme) triple yields
// the same ID across calls, and that normalization (case / whitespace) does not
// change the result.
func TestProxyIDStable(t *testing.T) {
	first := ProxyID("1.2.3.4", 8080, "http")
	second := ProxyID("1.2.3.4", 8080, "http")
	assert.Equal(t, first, second, "ID must be deterministic")
}

// TestProxyIDNormalization checks that scheme casing and surrounding whitespace
// are normalized before hashing.
func TestProxyIDNormalization(t *testing.T) {
	assert.Equal(t, ProxyID("1.2.3.4", 8080, "HTTP"),
		ProxyID("1.2.3.4", 8080, "http"))
	assert.Equal(t, ProxyID(" 1.2.3.4 ", 8080, "http"),
		ProxyID("1.2.3.4", 8080, "http"))
}

// TestProxyIDHex ensures the ID is a lowercase hex string of the expected
// length (40 chars for SHA-1).
func TestProxyIDHex(t *testing.T) {
	id := ProxyID("10.0.0.1", 3128, "socks5")
	assert.Len(t, id, 40)
	// Must be lowercase hex.
	assert.Equal(t, strings.ToLower(id), id)
}

// TestProxyIDDistinct confirms different inputs produce different IDs.
func TestProxyIDDistinct(t *testing.T) {
	a := ProxyID("1.2.3.4", 80, "http")
	b := ProxyID("1.2.3.4", 8080, "http")
	c := ProxyID("1.2.3.4", 8080, "socks5")
	d := ProxyID("5.6.7.8", 8080, "http")
	assert.NotEqual(t, a, b)
	assert.NotEqual(t, b, c)
	assert.NotEqual(t, b, d)
}

// TestStatusFromChecks covers the derivation matrix used by the API.
func TestStatusFromChecks(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		p    Proxy
		want NodeStatus
	}{
		{"blacklisted preserved", Proxy{Status: StatusBlacklisted, Alive: true, LastCheck: now}, StatusBlacklisted},
		{"disabled preserved", Proxy{Status: StatusDisabled, Alive: true, LastCheck: now}, StatusDisabled},
		{"enabled flag false -> disabled", Proxy{Enabled: false, Alive: true, LastCheck: now}, StatusDisabled},
		{"no checks -> pending", Proxy{Enabled: true}, StatusPending},
		{"alive after check -> healthy", Proxy{Enabled: true, Alive: true, LastCheck: now}, StatusHealthy},
		{"dead after check -> unavailable", Proxy{Enabled: true, Alive: false, LastCheck: now}, StatusUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.p.StatusFromChecks())
		})
	}
}

// TestCurrentStatus verifies explicit blacklist/disabled win, others re-derive.
func TestCurrentStatus(t *testing.T) {
	now := time.Now()
	assert.Equal(t, StatusBlacklisted, Proxy{Status: StatusBlacklisted, Alive: true, LastCheck: now}.CurrentStatus())
	assert.Equal(t, StatusDisabled, Proxy{Status: StatusDisabled, Alive: true, LastCheck: now}.CurrentStatus())
	// Empty explicit status derives.
	assert.Equal(t, StatusHealthy, Proxy{Enabled: true, Alive: true, LastCheck: now}.CurrentStatus())
}

// TestSuccessRate covers the cumulative ratio.
func TestSuccessRate(t *testing.T) {
	assert.Equal(t, 0.0, Proxy{}.SuccessRate())
	assert.InDelta(t, 0.75, Proxy{SuccessCount: 3, FailureCount: 1}.SuccessRate(), 1e-9)
	assert.InDelta(t, 1.0, Proxy{SuccessCount: 5}.SuccessRate(), 1e-9)
}

// TestDisplayName covers name/raw/fallback ordering.
func TestDisplayName(t *testing.T) {
	assert.Equal(t, "my-node", Proxy{Name: "my-node"}.DisplayName())
	assert.Equal(t, "raw-line", Proxy{Raw: "raw-line"}.DisplayName())
	assert.Equal(t, "1.2.3.4:8080", Proxy{Host: "1.2.3.4", Port: 8080}.DisplayName())
}

// TestAnonymityOrUnknown covers the contract default.
func TestAnonymityOrUnknown(t *testing.T) {
	assert.Equal(t, AnonymityUnknown, Proxy{}.AnonymityOrUnknown())
	assert.Equal(t, AnonymityElite, Proxy{Anonymity: AnonymityElite}.AnonymityOrUnknown())
}

// --- ConfigHashOf ----------------------------------------------------------
//
// ConfigHashOf produces a SHA-256 fingerprint of a node's connection config
// (Host, Port, Username, Password, Transport), used as the scheduler dedup key.
// Scheme is intentionally EXCLUDED so the schemePriority tie-break can collapse
// cross-protocol siblings (socks5 vs http on the same endpoint). These tests
// pin the invariants called out in the Worktree 4 spec.

// TestConfigHashOf_Determinism verifies the same config yields the same hash
// across calls and is a 64-char lowercase hex SHA-256.
func TestConfigHashOf_Determinism(t *testing.T) {
	p := Proxy{Host: "1.2.3.4", Port: 8080, Scheme: SchemeSocks5, Username: "u", Password: "pw"}
	first := ConfigHashOf(p)
	second := ConfigHashOf(p)
	assert.Equal(t, first, second, "ConfigHashOf must be deterministic")
	assert.Len(t, first, 64, "SHA-256 hex is 64 chars")
	assert.Equal(t, strings.ToLower(first), first, "must be lowercase hex")
}

// TestConfigHashOf_DisplayFieldsExcluded verifies that display/runtime fields
// (Name, Raw, Tags, Source, Country, Alive, LatencyMs, ...) do NOT participate
// in the hash: two nodes with the same connection config but different display
// metadata collapse to the same hash (so cross-source duplicates dedup).
func TestConfigHashOf_DisplayFieldsExcluded(t *testing.T) {
	base := Proxy{Host: "5.6.7.8", Port: 3128, Scheme: SchemeHTTP, Username: "u", Password: "pw"}
	variant := base
	variant.Name = "renamed-node"
	variant.Raw = "ss://different-raw-line"
	variant.Tags = []string{"us", "premium"}
	variant.Source = "other-source"
	variant.Country = "US"
	variant.Alive = true
	variant.LatencyMs = 123
	variant.SpeedKBps = 999
	variant.SuccessCount = 10
	variant.IPQualityScore = 88
	variant.EgressIP = "203.0.113.5"
	variant.ConfigHash = "should-not-feed-back"
	assert.Equal(t, ConfigHashOf(base), ConfigHashOf(variant),
		"display/runtime/quality fields must not affect the config hash")
}

// TestConfigHashOf_CredentialsParticipate verifies that the SAME host:port
// with a DIFFERENT password yields a DIFFERENT hash — the core correctness fix
// (the old host:port dedup key collapsed these, losing one credential set).
func TestConfigHashOf_CredentialsParticipate(t *testing.T) {
	a := Proxy{Host: "9.9.9.9", Port: 1080, Scheme: SchemeSocks5, Username: "u", Password: "old"}
	b := Proxy{Host: "9.9.9.9", Port: 1080, Scheme: SchemeSocks5, Username: "u", Password: "new"}
	assert.NotEqual(t, ConfigHashOf(a), ConfigHashOf(b),
		"different password on same host:port must yield different hash")
	// Username participates too.
	c := Proxy{Host: "9.9.9.9", Port: 1080, Scheme: SchemeSocks5, Username: "other", Password: "old"}
	assert.NotEqual(t, ConfigHashOf(a), ConfigHashOf(c),
		"different username on same host:port must yield different hash")
}

// TestConfigHashOf_SchemeExcluded verifies that Scheme is INTENTIONALLY not in
// the hash: socks5 and http on the same endpoint share a ConfigHash, so the
// scheduler's schemePriority tie-break can collapse cross-protocol siblings
// (the pool's "same IP:port tested once" guarantee).
func TestConfigHashOf_SchemeExcluded(t *testing.T) {
	socks := Proxy{Host: "10.0.0.1", Port: 8080, Scheme: SchemeSocks5, Username: "u", Password: "pw"}
	httpProxy := Proxy{Host: "10.0.0.1", Port: 8080, Scheme: SchemeHTTP, Username: "u", Password: "pw"}
	assert.Equal(t, ConfigHashOf(socks), ConfigHashOf(httpProxy),
		"scheme must be excluded from ConfigHash so cross-protocol dedup works")
}

// TestConfigHashOf_TransportParticipates verifies that Transport options (ws
// path, cipher, sni, reality, ...) participate: nodes on the same host:port
// with the same credentials but different transport options are distinct.
func TestConfigHashOf_TransportParticipates(t *testing.T) {
	base := Proxy{Host: "1.1.1.1", Port: 443, Scheme: SchemeVMess, Username: "", Password: ""}
	withWS := base
	withWS.Transport = &Transport{Network: "ws", WSPath: "/ray"}
	withGRPC := base
	withGRPC.Transport = &Transport{Network: "grpc", GRPCService: "v2ray-service"}
	assert.NotEqual(t, ConfigHashOf(base), ConfigHashOf(withWS),
		"adding a ws transport must change the hash")
	assert.NotEqual(t, ConfigHashOf(withWS), ConfigHashOf(withGRPC),
		"different transport options must yield different hashes")
	// Two transports that differ only in ws-path are distinct.
	a := base
	a.Transport = &Transport{Network: "ws", WSPath: "/path-a"}
	b := base
	b.Transport = &Transport{Network: "ws", WSPath: "/path-b"}
	assert.NotEqual(t, ConfigHashOf(a), ConfigHashOf(b),
		"different ws-path must yield different hash")
}

// TestConfigHashOf_NilVsNonNullTransport verifies that a nil Transport
// (marshals to `null`) is distinct from a non-nil zero-value Transport
// (marshals to `{}`). "No transport metadata" and "empty transport metadata"
// are not the same thing.
func TestConfigHashOf_NilVsNonNullTransport(t *testing.T) {
	nilT := Proxy{Host: "2.2.2.2", Port: 443, Scheme: SchemeSS}
	emptyT := Proxy{Host: "2.2.2.2", Port: 443, Scheme: SchemeSS, Transport: &Transport{}}
	assert.NotEqual(t, ConfigHashOf(nilT), ConfigHashOf(emptyT),
		"nil Transport must not collide with non-nil empty Transport")
}

// TestConfigHashOf_HostPortAndTransportShape covers the remaining shape
// axes: Host, Port, and the nil-vs-non-nil transport boundary all participate.
func TestConfigHashOf_HostPortAndTransportShape(t *testing.T) {
	// Host participates.
	assert.NotEqual(t,
		ConfigHashOf(Proxy{Host: "1.1.1.1", Port: 80}),
		ConfigHashOf(Proxy{Host: "2.2.2.2", Port: 80}),
		"different host must yield different hash")
	// Port participates.
	assert.NotEqual(t,
		ConfigHashOf(Proxy{Host: "1.1.1.1", Port: 80}),
		ConfigHashOf(Proxy{Host: "1.1.1.1", Port: 8080}),
		"different port must yield different hash")
	// Same config with same transport pointer-equivalent content hashes equal.
	a := Proxy{Host: "3.3.3.3", Port: 443, Transport: &Transport{Network: "ws", WSPath: "/x"}}
	b := Proxy{Host: "3.3.3.3", Port: 443, Transport: &Transport{Network: "ws", WSPath: "/x"}}
	assert.Equal(t, ConfigHashOf(a), ConfigHashOf(b),
		"same transport content must yield same hash")
}

