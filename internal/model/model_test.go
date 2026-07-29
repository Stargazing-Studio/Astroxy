package model

import (
	"strings"
	"testing"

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
