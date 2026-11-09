package proxydial

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/crypto/hkdf"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// vlessDialer uses the VLESS TCP wire format, with optional TLS/Reality.
type vlessDialer struct{}

// realityMaxShortIDLen is the maximum length (in bytes) of a reality short-id.
// Reality short-ids are up to 8 bytes; the encoded form is hex (up to 16 chars).
const realityMaxShortIDLen = 8

// utlsFingerprint maps a clash/mihomo fingerprint string ("chrome",
// "firefox", "safari", "edge", ...) to a utls ClientHelloID. Empty or
// unrecognised values default to Chrome, the most common and broadly accepted
// browser fingerprint.
func utlsFingerprint(name string) utls.ClientHelloID {
	switch name {
	case "firefox":
		return utls.HelloFirefox_Auto
	case "safari":
		return utls.HelloSafari_Auto
	case "edge":
		return utls.HelloEdge_Auto
	case "ios":
		return utls.HelloIOS_Auto
	case "360":
		return utls.Hello360_Auto
	case "qq":
		return utls.HelloQQ_Auto
	case "random":
		return utls.HelloRandomized
	case "chrome", "":
		return utls.HelloChrome_Auto
	default:
		// Unknown fingerprint string: fall back to Chrome rather than refusing
		// the probe — Chrome is the safest default (most servers accept it).
		return utls.HelloChrome_Auto
	}
}

// Dial dials target through the vless node p.
func (d *vlessDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("vless: bad target %q: %w", target, err)
	}
	if p.Password == "" {
		return nil, fmt.Errorf("vless: empty uuid")
	}
	uuid, err := parseVLESSUUID(p.Password)
	if err != nil {
		return nil, fmt.Errorf("vless: %w", err)
	}
	sni := p.Host
	skipCert := false
	useTLS := true
	fingerprint := "" // default chrome
	isReality := false
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			sni = t.SNI
		}
		skipCert = t.SkipCert
		if t.PublicKey != "" {
			// reality node: the SNI is the camouflage domain (the real site
			// the reality server impersonates). dialReality forges a real
			// browser ClientHello AND embeds the X25519+AEAD reality auth blob
			// into the session_id (see package doc). SkipCert is forced true:
			// reality server authentication is done by the reality verifier
			// (HMAC-SHA512 over the leaf cert), not by normal x509 SNI matching.
			isReality = true
			skipCert = true
		}
		fingerprint = t.Fingerprint
		// network ws/grpc transport is not implemented in-band.
		switch t.Network {
		case "ws", "grpc", "h2", "http":
			return nil, fmt.Errorf("%w: vless+%s transport", ErrUnsupported, t.Network)
		}
		if !t.TLS {
			useTLS = false
		}
	}
	if p.Port <= 0 {
		return nil, fmt.Errorf("vless: bad port %d", p.Port)
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	raw, finish, err := dialTCP(ctx, addr)
	if err != nil {
		return nil, fmt.Errorf("vless: dial %s: %w", addr, err)
	}
	defer finish()
	var conn net.Conn = raw
	if useTLS {
		var tlsConn net.Conn
		if isReality {
			tlsConn, err = dialReality(ctx, raw, sni, fingerprint, p.Transport)
		} else {
			tlsConn, err = dialVLESSTLS(ctx, raw, sni, skipCert, fingerprint)
		}
		if err != nil {
			_ = raw.Close()
			if isReality {
				return nil, fmt.Errorf("vless: reality handshake: %w", err)
			}
			return nil, fmt.Errorf("vless: tls handshake: %w", err)
		}
		conn = tlsConn
	}
	// VLESS encodes port before address, with domain=2 and IPv6=3.
	atyp, addrBuf, err := socksAddr(host, portStr)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("vless: encode addr: %w", err)
	}
	hdr := make([]byte, 0, 1+16+1+1+1+len(addrBuf))
	hdr = append(hdr, 0x00)    // version
	hdr = append(hdr, uuid...) // 16-byte uuid
	hdr = append(hdr, 0x00)    // addon length = 0
	hdr = append(hdr, 0x01)    // command: TCP CONNECT
	hdr = append(hdr, addrBuf[len(addrBuf)-2:]...)
	if atyp == 3 {
		atyp = 2
	} else if atyp == 4 {
		atyp = 3
	}
	hdr = append(hdr, atyp)
	hdr = append(hdr, addrBuf[:len(addrBuf)-2]...)
	if _, err := conn.Write(hdr); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("vless: write header: %w", err)
	}
	return &vlessResponseConn{Conn: conn}, nil
}

// dialVLESSTLS wraps the raw TCP conn in a utls UConn and drives the TLS
// handshake. The ClientHello is forged with the selected browser fingerprint
// and the SNI; this matches what Mihomo emits for fingerprint nodes, so the
// probe is representative of the forward path. Returns a net.Conn (the
// *utls.UConn) ready for the VLESS header.
func dialVLESSTLS(ctx context.Context, raw net.Conn, sni string, skipCert bool, fingerprint string) (net.Conn, error) {
	cfg := &utls.Config{
		ServerName:         sni,
		InsecureSkipVerify: skipCert,
		MinVersion:         utls.VersionTLS12,
	}
	uConn := utls.UClient(raw, cfg, utlsFingerprint(fingerprint))
	if err := uConn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return uConn, nil
}

// dialReality implements the full reality session_ticket authentication
// handshake over the raw TCP conn, faithfully porting Mihomo's GetRealityConn
// algorithm to standard refraction-networking/utls v1.8.2.
//
// Steps (see the package doc for the rationale):
//  1. Parse the server reality public-key (base64url, 32-byte X25519) and
//     short-id (hex, <=8 bytes) from the Transport.
//  2. Build a utls UConn with the camouflage SNI and the selected browser
//     fingerprint; InsecureSkipVerify is true because reality authenticates via
//     the verifier, not x509. SessionTicketsDisabled=true and VerifyConnection
//     is set to the reality verifier.
//  3. BuildHandshakeState() to materialise the ClientHello (Hello.Raw,
//     Hello.SessionId, Hello.Random, State13.KeyShareKeys).
//  4. Forge the reality auth blob into Hello.SessionId:
//     - zero the raw sessionId bytes at Hello.Raw[39:71] (Go issue #5373).
//     - put the current unix time (BE uint64) into Hello.SessionId[:8],
//     copy shortID into Hello.SessionId[8:], then stamp the reality
//     version header: SessionId[0]=1, [1]=8, [2]=2.
//     - authKey = ecdheKey.ECDH(serverPublicKey) where ecdheKey is the utls
//     key-share private key (KeyShareKeys.Ecdhe, falling back to
//     MlkemEcdhe). The shared secret is stretched with
//     HKDF-SHA256(salt=Hello.Random[:20], info="REALITY").
//     - seal Hello.SessionId[:16] with AES-256-GCM(nonce=Hello.Random[20:32],
//     aad=Hello.Raw) and write the ciphertext back to SessionId[:16].
//     - copy the modified SessionId back into Hello.Raw[39:].
//  5. HandshakeContext(ctx) drives the TLS handshake; the reality verifier is
//     called back during the handshake and sets `verified=true` if the server's
//     leaf cert authenticates via HMAC-SHA512(authKey, ed25519 pubkey).
//  6. If the verifier did not confirm reality auth, return an error (strict
//     server rejected us / the camouflage site answered instead).
func dialReality(ctx context.Context, raw net.Conn, serverName, fingerprint string, t *model.Transport) (net.Conn, error) {
	realityCfg, err := parseRealityConfig(t)
	if err != nil {
		return nil, err
	}

	verifier := &realityVerifier{serverName: serverName}
	uConfig := &utls.Config{
		ServerName:             serverName,
		InsecureSkipVerify:     true,
		SessionTicketsDisabled: true,
		VerifyConnection:       verifier.VerifyConnection,
		MinVersion:             utls.VersionTLS12,
	}

	uConn := utls.UClient(raw, uConfig, utlsFingerprint(fingerprint))
	verifier.uconn = uConn
	if err := uConn.BuildHandshakeState(); err != nil {
		return nil, fmt.Errorf("build handshake state: %w", err)
	}

	hello := uConn.HandshakeState.Hello
	// The session_id lives at raw ClientHello offset 39 (after: handshake type
	// (1) + handshake length (3) + client version (2) + random (32) + sessionId
	// length (1) = 39). Zero it in the raw bytes first — Go's crypto/tls leaves
	// the raw sessionId stale in some builds (https://github.com/golang/go/issues/5373).
	rawSessionID := hello.Raw[39 : 39+32]
	for i := range rawSessionID {
		rawSessionID[i] = 0
	}

	// Reality session_id layout (matches Mihomo exactly):
	//   [0:8]   = unix time (BE uint64), but bytes [0],[1],[2] are overwritten
	//             below with the reality protocol header (1, 8, 2).
	//   [8:8+n] = short-id (n = len(shortID), up to 8).
	//   [0:16]  = later replaced by the AEAD-sealed auth ciphertext.
	binary.BigEndian.PutUint64(hello.SessionId[:8], uint64(time.Now().Unix()))
	copy(hello.SessionId[8:], realityCfg.shortID[:])
	hello.SessionId[0] = 1
	hello.SessionId[1] = 8
	hello.SessionId[2] = 2

	// Resolve the utls-generated X25519 key-share private key used to derive
	// the reality authKey via ECDH with the server's reality public key.
	keyShareKeys := uConn.HandshakeState.State13.KeyShareKeys
	if keyShareKeys == nil {
		return nil, errors.New("reality: nil keyShareKeys (utls did not generate a key share)")
	}
	ecdheKey := keyShareKeys.Ecdhe
	if ecdheKey == nil {
		ecdheKey = keyShareKeys.MlkemEcdhe
	}
	if ecdheKey == nil {
		return nil, errors.New("reality: nil ecdheKey (utls did not generate an X25519 key share)")
	}
	authKey, err := ecdheKey.ECDH(realityCfg.publicKey)
	if err != nil {
		return nil, fmt.Errorf("reality: ECDH: %w", err)
	}
	if authKey == nil {
		return nil, errors.New("reality: nil auth_key")
	}
	verifier.authKey = authKey

	// Stretch the shared secret with HKDF-SHA256 (salt = Hello.Random[:20],
	// info = "REALITY"). hkdf.New returns an io.Reader; Read overwrites the
	// authKey buffer in place with the derived key.
	if _, err := hkdf.New(sha256.New, authKey, hello.Random[:20], []byte("REALITY")).Read(authKey); err != nil {
		return nil, fmt.Errorf("reality: hkdf: %w", err)
	}

	// AEAD-seal the session_id auth blob: nonce = Hello.Random[20:32],
	// plaintext = Hello.SessionId[:16], additional data = Hello.Raw (the full
	// ClientHello up to and including the session_id, which binds the auth to
	// this exact ClientHello). The 16-byte ciphertext + 16-byte GCM tag
	// overwrite SessionId[:0] (i.e. the first 32 bytes of SessionId).
	aesBlock, err := aes.NewCipher(authKey)
	if err != nil {
		return nil, fmt.Errorf("reality: aes new: %w", err)
	}
	aeadCipher, err := cipher.NewGCM(aesBlock)
	if err != nil {
		return nil, fmt.Errorf("reality: gcm new: %w", err)
	}
	aeadCipher.Seal(hello.SessionId[:0], hello.Random[20:], hello.SessionId[:16], hello.Raw)

	// Propagate the forged session_id back into the raw ClientHello bytes that
	// will actually be sent on the wire.
	copy(hello.Raw[39:], hello.SessionId)

	if err := uConn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("tls handshake: %w", err)
	}

	if !verifier.verified {
		// The TLS handshake completed (so the server spoke TLS) but the reality
		// auth blob was not confirmed by the server's cert — i.e. we reached
		// the camouflage site rather than the reality server, or the server is
		// a strict reality node that silently rejected us. Either way the node
		// is not usable through the reality path.
		return nil, errors.New("reality: authentication failed (server did not confirm the session_id auth blob)")
	}
	return uConn, nil
}

// realityConfig holds the parsed reality server credentials.
type realityConfig struct {
	publicKey *ecdh.PublicKey // X25519 public key, base64url-decoded from Transport.PublicKey
	shortID   [realityMaxShortIDLen]byte
}

// parseRealityConfig decodes the reality public-key (base64url, 32-byte X25519)
// and short-id (hex, <=8 bytes) from the transport fields, matching Mihomo's
// RealityOptions.Parse.
func parseRealityConfig(t *model.Transport) (*realityConfig, error) {
	if t == nil {
		return nil, errors.New("reality: missing transport")
	}
	rc := &realityConfig{}

	const x25519ScalarSize = 32
	publicKey, err := base64.RawURLEncoding.DecodeString(t.PublicKey)
	if err != nil || len(publicKey) != x25519ScalarSize {
		return nil, fmt.Errorf("reality: invalid public key (want base64url %d-byte X25519): %w", x25519ScalarSize, err)
	}
	rc.publicKey, err = ecdh.X25519().NewPublicKey(publicKey)
	if err != nil {
		return nil, fmt.Errorf("reality: invalid public key: %w", err)
	}

	n := hex.DecodedLen(len(t.ShortID))
	if n > realityMaxShortIDLen {
		return nil, fmt.Errorf("reality: short id too long (decoded %d bytes, max %d)", n, realityMaxShortIDLen)
	}
	decoded, err := hex.DecodeString(t.ShortID)
	if err != nil {
		return nil, fmt.Errorf("reality: invalid short id (want hex): %w", err)
	}
	copy(rc.shortID[:], decoded)

	return rc, nil
}

// realityVerifier implements utls.Config.VerifyConnection. During the TLS
// handshake utls calls VerifyConnection with the negotiated ConnectionState;
// the verifier confirms the server is the genuine reality server (not just the
// camouflage site) using the reality authKey derived from the X25519 ECDH.
//
// If the leaf certificate's public key is ed25519 and its signature equals
// HMAC-SHA512(authKey, pubkey), the reality authentication is confirmed and
// `verified` is set true. Otherwise a normal x509 chain verification runs
// against the camouflage SNI — this handles the (rare) case of a reality server
// that falls back to a real cert.
type realityVerifier struct {
	uconn      *utls.UConn
	serverName string
	authKey    []byte
	verified   bool
}

// VerifyConnection is the utls Config.VerifyConnection callback.
func (c *realityVerifier) VerifyConnection(state utls.ConnectionState) error {
	if len(state.PeerCertificates) == 0 {
		return errors.New("reality: server presented no certificates")
	}
	cert := state.PeerCertificates[0]
	if pub, ok := cert.PublicKey.(ed25519.PublicKey); ok {
		h := hmac.New(sha512.New, c.authKey)
		h.Write(pub)
		if hmac.Equal(h.Sum(nil), cert.Signature) {
			c.verified = true
			return nil
		}
	}
	// Fallback: normal x509 verification against the camouflage SNI. A strict
	// reality server will not reach here with a valid chain, so this mostly
	// surfaces a clearer x509 error to the operator.
	opts := x509.VerifyOptions{
		DNSName:       c.serverName,
		Intermediates: x509.NewCertPool(),
	}
	for _, chainCert := range state.PeerCertificates[1:] {
		opts.Intermediates.AddCert(chainCert)
	}
	if _, err := cert.Verify(opts); err != nil {
		return fmt.Errorf("reality: server cert verification failed: %w", err)
	}
	return nil
}

// parseVLESSUUID parses a vless uuid in the canonical 8-4-4-4-12 hex form (with
// or without dashes) into 16 raw bytes. The VLESS wire format expects the uuid
// as 16 bytes in the standard big-endian layout.
func parseVLESSUUID(s string) ([]byte, error) {
	clean := make([]byte, 0, 36)
	for _, c := range s {
		if c == '-' {
			continue
		}
		clean = append(clean, byte(c))
	}
	if len(clean) != 32 {
		return nil, fmt.Errorf("uuid: bad length %d", len(clean))
	}
	out := make([]byte, 16)
	for i := 0; i < 16; i++ {
		hi, ok1 := hexNibble(clean[i*2])
		lo, ok2 := hexNibble(clean[i*2+1])
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("uuid: bad hex at %d", i*2)
		}
		out[i] = hi<<4 | lo
	}
	return out, nil
}

// hexNibble maps an ASCII hex char to its 0-15 nibble value.
func hexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

type vlessResponseConn struct {
	net.Conn
	once sync.Once
	err  error
}

func (c *vlessResponseConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.once.Do(func() {
		var header [2]byte
		if _, c.err = io.ReadFull(c.Conn, header[:]); c.err != nil {
			return
		}
		if header[0] != 0 {
			c.err = fmt.Errorf("vless: invalid response version %d", header[0])
			return
		}
		_, c.err = io.CopyN(io.Discard, c.Conn, int64(header[1]))
	})
	if c.err != nil {
		return 0, c.err
	}
	return c.Conn.Read(p)
}
