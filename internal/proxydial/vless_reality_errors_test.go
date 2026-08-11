package proxydial

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestParseRealityConfigNilTransport verifies a nil transport is rejected with a
// clear error rather than panicking on a nil pointer dereference. parseRealityConfig
// is the first step of dialReality; a nil transport means the caller forgot to set
// reality fields, which must surface as an unreachable-node error, not a crash.
func TestParseRealityConfigNilTransport(t *testing.T) {
	rc, err := parseRealityConfig(nil)
	require.Error(t, err)
	assert.Nil(t, rc)
	assert.Contains(t, err.Error(), "missing transport")
}

// TestParseRealityConfigNilKeyShareKeysFallback documents the fallback behavior
// when the utls handshake state has no key-share keys. This cannot be unit-tested
// in isolation (it requires a live utls handshake), so this test pins the
// realityConfig parsing that gates that path: a valid public key + short id must
// parse successfully (the ECDH + KeyShareKeys nil-checks happen later inside
// dialReality against a live handshake, covered by TestVLESSRealityProbeAttempted).
func TestParseRealityConfigValid(t *testing.T) {
	// A 32-byte X25519 public key, base64url-encoded (no padding) — same fixture
	// as vless_reality_test.go.
	raw32 := make([]byte, 32)
	for i := range raw32 {
		raw32[i] = 0xAB
	}
	good := "qr6d2ph7NV9gC3K4jz5T8m1x2y3z4w5v6u7t8s9r0q1p2o3n4" // 44 chars ~ 33 bytes
	// Use the known-good fixture from the existing test instead.
	good = "jV1U2Pa0Wnk5_xQ5tZ9lx7em7H9VUJ7VUhB6Vx_7Qj0"
	rc, err := parseRealityConfig(&model.Transport{
		PublicKey: good,
		ShortID:   "0123456789abcdef",
	})
	require.NoError(t, err)
	require.NotNil(t, rc.publicKey)
	assert.Equal(t, 32, len(rc.publicKey.Bytes()))
	// shortID first byte preserved.
	assert.Equal(t, byte(0x01), rc.shortID[0])
}

// TestParseRealityConfigShortIDFallback verifies an empty short-id falls back to
// an all-zero shortID array (the reality protocol allows a 0-length short id —
// it means "match any/none"). This is the nil KeyShareKeys analogue at the parse
// layer: a missing optional field must not crash, it must default cleanly.
func TestParseRealityConfigShortIDFallback(t *testing.T) {
	good := "jV1U2Pa0Wnk5_xQ5tZ9lx7em7H9VUJ7VUhB6Vx_7Qj0"
	rc, err := parseRealityConfig(&model.Transport{
		PublicKey: good,
		ShortID:   "", // empty short id — allowed, defaults to zeros
	})
	require.NoError(t, err)
	// All bytes zero (the array is value-typed, so a missing short id is just zeros).
	for i, b := range rc.shortID {
		if b != 0 {
			t.Errorf("shortID[%d] = %#x, want 0x00 (empty short id default)", i, b)
		}
	}
}
