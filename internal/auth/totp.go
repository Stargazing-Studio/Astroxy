// Package auth (totp.go) implements RFC 6238 time-based one-time passwords
// (TOTP) using only the standard library — crypto/hmac + crypto/sha1 +
// encoding/binary — so 2FA (C10) adds no third-party dependency. The
// algorithm is the HOTP counter variant: TOTP replaces the counter with
// floor(unix_time / period), defaulting to a 30s period as every TOTP app
// expects. Secrets are 20-byte random values encoded as base32 (RFC 4648),
// the format authenticator apps store in an otpauth:// URI.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// totpPeriod is the time step in seconds. 30s is the de-facto standard every
// authenticator app (Google Authenticator, Authy, 1Password, …) uses.
const totpPeriod = 30

// totpDigits is the number of decimal digits in a code. 6 is universal.
const totpDigits = 6

// totpSecretBytes is the HMAC key length. 20 bytes (160 bits) matches SHA-1's
// block size and is the common recommendation.
const totpSecretBytes = 20

// totpSkew is the number of periods (before and after) a code is accepted, so a
// code generated just before or after the server's clock tick still validates.
// ±1 period = ±30s tolerance, the conventional setting.
const totpSkew = 1

// GenerateSecret returns a fresh base32-encoded TOTP secret (20 random bytes
// → 32 base32 chars). The caller stores it on the User record and renders the
// otpauth:// URI via URI() for a QR code.
func GenerateSecret() (string, error) {
	var b [totpSecretBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	// StdEncoding includes padding; authenticator apps accept it, but the
	// otpauth:// secret is conventionally unpadded. Strip "=" for portability.
	return strings.TrimRight(base32.StdEncoding.EncodeToString(b[:]), "="), nil
}

// Code returns the TOTP code for secret at time t. secret is the base32 string
// from GenerateSecret (padding optional). The code is totpDigits decimal
// digits, zero-padded.
func Code(secret string, t time.Time) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	counter := uint64(t.Unix()) / totpPeriod
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, counter)
	sum := mac.Sum(nil)
	// Dynamic truncation (RFC 4226 §5.4): low 4 bits of the last nibble index
	// a 31-bit (sign-stripped) slice, mod 10^digits.
	offset := int(sum[len(sum)-1] & 0x0f)
	bin := (uint32(sum[offset])&0x7f)<<24 |
		uint32(sum[offset+1])<<16 |
		uint32(sum[offset+2])<<8 |
		uint32(sum[offset+3])
	mod := uint32(1)
	for i := 0; i < totpDigits; i++ {
		mod *= 10
	}
	code := bin % mod
	return padLeft(strconv.FormatUint(uint64(code), 10), totpDigits), nil
}

// Validate reports whether code is a valid TOTP for secret at the current time,
// accepting a code within ±totpSkew periods to absorb clock drift between the
// user's device and the server. The compare is constant-time per candidate so
// a brute-forcer learns nothing beyond "valid/invalid". An empty code or secret
// is never valid.
func Validate(secret, code string) bool {
	return ValidateAt(secret, code, time.Now(), totpSkew)
}

// ValidateAt is the clock-injectable form of Validate (used by tests with
// known RFC vectors). It returns true when code matches Code(secret, t±skew).
func ValidateAt(secret, code string, t time.Time, skew int) bool {
	code = strings.TrimSpace(code)
	if code == "" || secret == "" {
		return false
	}
	for d := -skew; d <= skew; d++ {
		want, err := Code(secret, t.Add(time.Duration(d)*time.Second*totpPeriod))
		if err != nil {
			return false
		}
		if hmac.Equal([]byte(want), []byte(code)) {
			return true
		}
	}
	return false
}

// URI builds the otpauth:// URI an authenticator app imports (by QR or manual
// entry). label is the account label (e.g. "Astroxy:admin"); issuer is the
// site/organization name ("Astroxy"); secret is the base32 from
// GenerateSecret. The result is URL-encoded for safe embedding in a QR.
func URI(label, secret, issuer string) string {
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", strconv.Itoa(totpDigits))
	q.Set("period", strconv.Itoa(totpPeriod))
	// otpauth://totp/<label>?<params>; the label may carry a colon but the
	// issuer prefix is optional when issuer is passed as a query param.
	return "otpauth://totp/" + url.PathEscape(label) + "?" + q.Encode()
}

// decodeSecret decodes a base32 TOTP secret, tolerating missing padding and
// case (authenticator apps vary). Returns the raw HMAC key bytes.
func decodeSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.TrimSpace(secret))
	// base32.StdEncoding requires length a multiple of 8; re-pad if needed.
	if pad := len(s) % 8; pad != 0 {
		s += strings.Repeat("=", 8-pad)
	}
	return base32.StdEncoding.DecodeString(s)
}

// padLeft left-pads s with '0' to width n. Used to zero-pad short TOTP codes
// (e.g. "42" → "000042").
func padLeft(s string, n int) string {
	if len(s) >= n {
		return s
	}
	return strings.Repeat("0", n-len(s)) + s
}
