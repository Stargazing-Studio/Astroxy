package proxydial

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	utls "github.com/refraction-networking/utls"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestFingerprintMapping verifies utlsFingerprint maps clash/mihomo fingerprint
// strings to the correct utls ClientHelloID. The mapping must match what
// Mihomo/sing-box emit for the same node so the probe is representative of the
// forward path. Empty and unknown strings default to Chrome (the safest, most
// broadly accepted browser fingerprint).
func TestFingerprintMapping(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want utls.ClientHelloID
	}{
		{"chrome", "chrome", utls.HelloChrome_Auto},
		{"chrome_explicit_120", "chrome_120", utls.HelloChrome_Auto}, // unknown variant -> chrome default
		{"firefox", "firefox", utls.HelloFirefox_Auto},
		{"safari", "safari", utls.HelloSafari_Auto},
		{"edge", "edge", utls.HelloEdge_Auto},
		{"ios", "ios", utls.HelloIOS_Auto},
		{"360", "360", utls.Hello360_Auto},
		{"qq", "qq", utls.HelloQQ_Auto},
		{"random", "random", utls.HelloRandomized},
		{"empty_defaults_to_chrome", "", utls.HelloChrome_Auto},
		{"unknown_defaults_to_chrome", "totally-bogus-browser", utls.HelloChrome_Auto},
		{"case_sensitive_unknown", "Chrome", utls.HelloChrome_Auto}, // uppercase is unknown -> chrome
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := utlsFingerprint(c.in)
			// Compare the Client (browser family) and Version fields. Seed and
			// Weights are nil for all the Auto variants we use, so a field-wise
			// equality check via the public struct works, but compare the two
			// identifying fields explicitly to be robust to future utls internals.
			if got.Client != c.want.Client {
				t.Errorf("fingerprint %q: Client = %q, want %q", c.in, got.Client, c.want.Client)
			}
			if got.Version != c.want.Version {
				t.Errorf("fingerprint %q: Version = %q, want %q", c.in, got.Version, c.want.Version)
			}
		})
	}
}

// TestFingerprintMappingNonZero confirms every mapped fingerprint is a real
// (non-zero) ClientHelloID — a regression guard against accidentally returning
// the zero value when a new fingerprint string is added without a case.
func TestFingerprintMappingNonZero(t *testing.T) {
	for _, in := range []string{"chrome", "firefox", "safari", "edge", "ios", "360", "qq", "random", "", "bogus"} {
		got := utlsFingerprint(in)
		if got.Client == "" {
			t.Errorf("fingerprint %q returned zero-value ClientHelloID", in)
		}
	}
}

// TestRealityPublicKeyParse verifies the reality public-key is decoded as
// base64url into a 32-byte X25519 key. This is the first step of the reality
// handshake; a wrong-length or non-base64 value must fail clearly so the node
// is reported unreachable rather than probing with a garbage key.
func TestRealityPublicKeyParse(t *testing.T) {
	// A 32-byte X25519 public key, base64url-encoded (no padding).
	raw32 := bytes.Repeat([]byte{0xAB}, 32)
	good := base64.RawURLEncoding.EncodeToString(raw32)

	t.Run("valid", func(t *testing.T) {
		rc, err := parseRealityConfig(&model.Transport{PublicKey: good, ShortID: "0123"})
		require.NoError(t, err)
		require.NotNil(t, rc.publicKey)
		assert.Equal(t, 32, len(rc.publicKey.Bytes()))
	})

	t.Run("wrong_length", func(t *testing.T) {
		// 31 bytes — must be rejected.
		bad := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x01}, 31))
		_, err := parseRealityConfig(&model.Transport{PublicKey: bad, ShortID: "01"})
		assert.Error(t, err)
	})

	t.Run("not_base64", func(t *testing.T) {
		_, err := parseRealityConfig(&model.Transport{PublicKey: "!!!not-base64!!!", ShortID: "01"})
		assert.Error(t, err)
	})

	t.Run("empty", func(t *testing.T) {
		// Empty public-key: base64 decode yields 0 bytes != 32, so it fails.
		// (Dial guards on t.PublicKey != "" before calling parseRealityConfig,
		// so an empty key never reaches here in practice; we assert the parser
		// still rejects it rather than probing with a nil key.)
		_, err := parseRealityConfig(&model.Transport{PublicKey: "", ShortID: "01"})
		assert.Error(t, err)
	})
}

// TestRealityShortIDParse verifies the reality short-id is decoded as hex,
// capped at realityMaxShortIDLen (8) bytes. Over-long or non-hex values fail.
func TestRealityShortIDParse(t *testing.T) {
	raw32 := bytes.Repeat([]byte{0xAB}, 32)
	good := base64.RawURLEncoding.EncodeToString(raw32)

	t.Run("valid_4_bytes", func(t *testing.T) {
		rc, err := parseRealityConfig(&model.Transport{PublicKey: good, ShortID: "01234567"})
		require.NoError(t, err)
		// shortID is stored as a fixed-size array; the decoded 4 bytes land in
		// the first 4 positions.
		assert.Equal(t, byte(0x01), rc.shortID[0])
		assert.Equal(t, byte(0x67), rc.shortID[3])
	})

	t.Run("valid_8_bytes", func(t *testing.T) {
		rc, err := parseRealityConfig(&model.Transport{PublicKey: good, ShortID: "0123456789abcdef"})
		require.NoError(t, err)
		assert.Equal(t, byte(0x01), rc.shortID[0])
		assert.Equal(t, byte(0xef), rc.shortID[7])
	})

	t.Run("too_long", func(t *testing.T) {
		// 9 bytes = 18 hex chars — exceeds the 8-byte cap.
		_, err := parseRealityConfig(&model.Transport{PublicKey: good, ShortID: "0123456789abcdef01"})
		assert.Error(t, err)
	})

	t.Run("not_hex", func(t *testing.T) {
		_, err := parseRealityConfig(&model.Transport{PublicKey: good, ShortID: "xyz"})
		assert.Error(t, err)
	})
}

// dialer against a loopback TCP listener. There is no real reality server on
// the loopback, so the uTLS handshake MUST fail — but the failure must come
// from the TLS handshake layer (a TLS alert / connection reset), proving the
// dialer actually attempted the uTLS+reality path instead of short-circuiting
// with ErrUnsupported (the old behavior). This is a negative test: the node is
// correctly reported as unreachable because we cannot complete the reality
// auth, and the error message is honest about the partial implementation.
func TestVLESSRealityProbeAttempted(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	// Server side: accept the TCP connection, then read the ClientHello bytes
	// (utls will write a real TLS 1.3 ClientHello) and immediately close
	// without responding. This forces the client's HandshakeContext to fail
	// with an io.EOF / unexpected EOF on reading the ServerHello.
	srvErrCh := make(chan error, 1)
	helloCh := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			srvErrCh <- err
			return
		}
		defer c.Close()
		// Read the first 5 bytes: TLS record header (1 byte type + 2 byte
		// version + 2 byte length). A real ClientHello starts with 0x16
		// (handshake) and version 0x0301 (TLS 1.0 backwards-compat). This
		// proves utls actually wrote a TLS ClientHello rather than the dialer
		// bailing out before any bytes were sent.
		hdr := make([]byte, 5)
		n, err := io.ReadFull(c, hdr)
		if err != nil {
			srvErrCh <- err
			return
		}
		helloCh <- hdr[:n]
		// Close without responding: client handshake fails reading ServerHello.
	}()

	p := model.Proxy{
		Host:     ln.Addr().(*net.TCPAddr).IP.String(),
		Port:     ln.Addr().(*net.TCPAddr).Port,
		Scheme:   model.SchemeVLESS,
		Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
		Transport: &model.Transport{
			TLS:         true,
			SNI:         "www.microsoft.com",
			PublicKey:   "jV1U2Pa0Wnk5_xQ5tZ9lx7em7H9VUJ7VUhB6Vx_7Qj0",
			ShortID:     "0123456789abcdef",
			Fingerprint: "chrome",
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	_, dialErr := (&vlessDialer{}).Dial(ctx, p, "example.com:80")

	// The dial MUST fail (no reality server on the loopback). The key
	// assertion is that it fails at the TLS handshake with a reality-scoped
	// error message, NOT with ErrUnsupported (the old short-circuit).
	if dialErr == nil {
		t.Fatal("reality dial unexpectedly succeeded against a non-reality loopback server")
	}
	// The error must mention reality/uTLS so the operator understands the
	// probe genuinely attempted the reality path.
	msg := dialErr.Error()
	if !strings.Contains(strings.ToLower(msg), "reality") && !strings.Contains(msg, "uTLS") {
		t.Errorf("error does not mention reality/uTLS path: %v", dialErr)
	}
	// It must NOT be the old ErrUnsupported short-circuit.
	if strings.Contains(msg, ErrUnsupported.Error()) {
		t.Errorf("error is the old ErrUnsupported short-circuit (should attempt uTLS): %v", dialErr)
	}

	// Server side must have received a TLS ClientHello record header — proving
	// utls wrote real TLS bytes, not that the dialer gave up before dialing.
	select {
	case hdr := <-helloCh:
		if len(hdr) < 1 {
			t.Fatalf("server read %d bytes of ClientHello", len(hdr))
		}
		// 0x16 = TLS handshake record type. A ClientHello is always a handshake
		// record; if utls wrote anything else (or nothing) the fingerprint
		// forgery is broken.
		if hdr[0] != 0x16 {
			t.Errorf("ClientHello record type = %#x, want 0x16 (handshake); first bytes: % x", hdr[0], hdr)
		}
	case err := <-srvErrCh:
		t.Fatalf("server side error reading ClientHello: %v", err)
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for server to read ClientHello — dialer never sent TLS bytes")
	}
}
