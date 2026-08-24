package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTOTPRFC6238Vectors verifies Code() against the canonical RFC 6238 test
// vectors at the algorithm level. The shared secret is the ASCII string
// "12345678901234567890" (20 bytes), which in base32 is
// "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" (the form an authenticator app stores).
// totp.go hardcodes totpDigits=6 for authenticator-app compatibility, so Code()
// returns the 6-digit truncation of the dynamic-truncation value. RFC 6238
// Appendix B publishes the same vectors at 8 digits; the production 6-digit code
// is the trailing 6 digits of each 8-digit value (e.g. "94287082" -> "287082").
// Asserting the 6-digit truncation at the RFC secret/timestamps locks the
// algorithm (HMAC-SHA1, big-endian counter = unix/30, dynamic truncation) against
// drift: if the algorithm breaks, the truncation breaks too.
func TestTOTPRFC6238Vectors(t *testing.T) {
	// base32 of ASCII "12345678901234567890" (no padding, as GenerateSecret emits).
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	cases := []struct {
		name string
		t    time.Time
		// want is the trailing 6 digits of the RFC 6238 Appendix B 8-digit vector
		// (totp.go truncates to 6 digits for authenticator-app compatibility).
		want string
	}{
		{"T=59", time.Unix(59, 0), "287082"},          // RFC 8-digit: 94287082
		{"T=1111111109", time.Unix(1111111109, 0), "081804"}, // RFC 8-digit: 07081804
		{"T=1111111111", time.Unix(1111111111, 0), "050471"}, // RFC 8-digit: 14050471
		{"T=1234567890", time.Unix(1234567890, 0), "005924"}, // RFC 8-digit: 89005924
		{"T=2000000000", time.Unix(2000000000, 0), "279037"}, // RFC 8-digit: 69279037
		{"T=20000000000", time.Unix(20000000000, 0), "353130"}, // RFC 8-digit: 65353130
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Code(secret, c.t)
			require.NoError(t, err)
			assert.Equal(t, c.want, got, "RFC 6238 vector at %s", c.name)
		})
	}
}

// TestTOTPValidateAtSkew verifies ValidateAt accepts the code at t, the code
// from the previous period (t-30s), and the code from the next period
// (t+30s) when skew=1 — the conventional ±1 period tolerance. A code from two
// periods away (t-60s) must be rejected, and skew=0 must reject the adjacent
// periods.
func TestTOTPValidateAtSkew(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	t0 := time.Unix(1234567890, 0)
	cur, err := Code(secret, t0)
	require.NoError(t, err)
	prev, err := Code(secret, t0.Add(-30*time.Second))
	require.NoError(t, err)
	next, err := Code(secret, t0.Add(30*time.Second))
	require.NoError(t, err)
	far, err := Code(secret, t0.Add(-60*time.Second))
	require.NoError(t, err)

	// skew=1 accepts current + both adjacent periods.
	assert.True(t, ValidateAt(secret, cur, t0, 1), "current code valid at skew=1")
	assert.True(t, ValidateAt(secret, prev, t0, 1), "previous-period code valid at skew=1")
	assert.True(t, ValidateAt(secret, next, t0, 1), "next-period code valid at skew=1")
	// A code two periods away is rejected even at skew=1.
	assert.False(t, ValidateAt(secret, far, t0, 1), "two-period-away code rejected at skew=1")
	// skew=0 only accepts the exact current period.
	assert.True(t, ValidateAt(secret, cur, t0, 0), "current code valid at skew=0")
	assert.False(t, ValidateAt(secret, prev, t0, 0), "previous-period code rejected at skew=0")
	assert.False(t, ValidateAt(secret, next, t0, 0), "next-period code rejected at skew=0")
}

// TestTOTPValidateRejectsEmpty verifies an empty code or secret never validates
// regardless of skew — a defensive guard so a missing field can't be smuggled
// through as a valid credential.
func TestTOTPValidateRejectsEmpty(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	t0 := time.Unix(1234567890, 0)
	assert.False(t, ValidateAt(secret, "", t0, 1), "empty code rejected")
	assert.False(t, ValidateAt("", "94287082", t0, 1), "empty secret rejected")
}

// TestTOTPGenerateSecretShape verifies a generated secret decodes back to the
// expected length (20 bytes) and round-trips through Code/ValidateAt — a
// smoke test that GenerateSecret produces secrets Code can consume.
func TestTOTPGenerateSecretShape(t *testing.T) {
	secret, err := GenerateSecret()
	require.NoError(t, err)
	assert.NotEmpty(t, secret)
	// A 20-byte secret base32-encodes to 32 chars (no padding after TrimRight).
	assert.Len(t, secret, 32, "20-byte secret is 32 base32 chars unpadded")
	t0 := time.Unix(1234567890, 0)
	code, err := Code(secret, t0)
	require.NoError(t, err)
	assert.Len(t, code, 6, "code is 6 digits")
	assert.True(t, ValidateAt(secret, code, t0, 1), "generated secret validates its own code")
}

// TestTOTPURIShape verifies URI() produces an otpauth:// URI carrying the
// secret, the SHA1 algorithm, 6 digits, and a 30s period — the shape an
// authenticator app parses when importing via QR.
func TestTOTPURIShape(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	u := URI("Astroxy:admin", secret, "Astroxy")
	assert.Contains(t, u, "otpauth://totp/")
	assert.Contains(t, u, "secret="+secret)
	assert.Contains(t, u, "algorithm=SHA1")
	assert.Contains(t, u, "digits=6")
	assert.Contains(t, u, "period=30")
}
