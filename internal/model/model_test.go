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
