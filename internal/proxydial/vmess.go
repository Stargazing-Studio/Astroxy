// Package proxydial implements per-scheme proxy-client handshakes shared by the
// checker (probe) and the entry listener (forward). This file implements the
// VMess AEAD client over raw TCP.
//
// VMess request format implemented here is the modern AEAD variant
// (v2fly v2ray-core v5.4.1+). The legacy AES-128-CFB header is not used for
// the in-process Dial path: every public v2fly server built since 2022 enforces
// AEAD and will silently drop / mis-route a legacy header, so a legacy-only
// client would falsely mark healthy nodes dead. AEAD is the only honest
// choice.
//
// Wire layout (request header), verified against v2fly
// proxy/vmess/aead/encrypt.go SealVMessAEADHeader:
//
//	[authID 16B]                         // AES-ECB(KDF16(cmdKey,"AES Auth ID Encryption"), [time BE 8][rand 4][crc32 4])
//	[sealed length 18B]                  // AES-128-GCM(KDF16(...,"VMess Header AEAD Key_Length",authID,nonce), KDF(...,"VMess Header AEAD Nonce_Length",authID,nonce)[:12], [len 2BE], AAD=authID)
//	[connectionNonce 8B]                 // random
//	[sealed payload N+16B]               // AES-128-GCM(KDF16(...,"VMess Header AEAD Key",authID,nonce), KDF(...,"VMess Header AEAD Nonce",authID,nonce)[:12], headerBuf, AAD=authID)
//
// KDF: nested HMAC-SHA256 chain keyed by "VMess AEAD KDF" root, then each path
// component wraps its parent as the HMAC key (see vmessHMacCreator in v2fly
// common/crypto/internal/kdf.go).
//
// Request header body (the plaintext fed into the payload AEAD), verified
// against v2ray-core encoding/client.go EncodeRequestHeader:
//
//	[1]  version = 0x01
//	[16] requestBodyIV   (random)
//	[16] requestBodyKey  (random)
//	[1]  responseAuth    (random)
//	[1]  options          = ChunkStream(0x01) | GlobalPadding(0x04) = 0x05
//	[1]  security|padding = paddingLen<<4 | securityType   (securityType: 0x03=AES-128-GCM, 0x05=ChaCha20-Poly1305, 0x00=none)
//	[1]  reserved = 0
//	[1]  command = 0x01 (TCP)
//	[2]  port (big-endian)
//	[1]  addrType (1=ipv4, 2=domain, 3=ipv6)
//	[N]  addr
//	[paddingLen] padding (random)
//	[4]  fnv1a-32 checksum over everything above
//
// Response header (server → client, after the request header is accepted):
//
//	[sealed length 18B]   // AES-128-GCM(KDF16(responseBodyKey,"AEAD Resp Header Len Key"), KDF(responseBodyIV,"AEAD Resp Header Len IV")[:12], [len 2BE], AAD=nil)
//	[sealed payload N+16] // AES-128-GCM(KDF16(responseBodyKey,"AEAD Resp Header Key"), KDF(responseBodyIV,"AEAD Resp Header IV")[:12], payload, AAD=nil)
//
// Where responseBodyKey = sha256(requestBodyKey)[:16], responseBodyIV = sha256(requestBodyIV)[:16].
//
// Body (after the response header): chunk-stream. Each chunk is
// [length 2BE + 16B tag][payload N + 16B tag] with a per-chunk AES-GCM
// authenticator keyed by requestBodyKey (request) / responseBodyKey (response),
// nonce = requestBodyIV / responseBodyIV with the first 2 bytes used as a
// big-endian counter. (See GenerateChunkNonce in encoding/client.go.)
//
// Only raw TCP transport is spoken in-process. ws/grpc/h2/http return
// ErrUnsupported: those transports layer an outer HTTP/2 framing that we
// intentionally do not replicate (Mihomo/Clash handles them natively; nodes
// are still imported and re-emitted into Clash subscriptions unchanged).
package proxydial

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"hash/crc32"
	"hash/fnv"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// vmessDialer implements the vmess AEAD client protocol over raw TCP.
type vmessDialer struct{}

// Dial dials target through the vmess node p. Only raw TCP ("tcp" or "") is
// supported; ws/grpc/h2/http return ErrUnsupported (those transports need an
// outer HTTP layer that we intentionally do not replicate in-process).
func (d *vmessDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	netw := "tcp"
	if t := p.Transport; t != nil && t.Network != "" {
		netw = t.Network
	}
	if netw != "tcp" && netw != "" {
		return nil, fmt.Errorf("%w: vmess %s (in-process client speaks raw TCP only; use Clash subscription for ws/grpc/h2)", ErrUnsupported, netw)
	}

	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("vmess: bad target %q: %w", target, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("vmess: bad port %q", portStr)
	}
	uuid, err := parseUUID(p.Password)
	if err != nil {
		return nil, fmt.Errorf("vmess: bad uuid: %w", err)
	}
	cmdKey := vmessCmdKey(uuid)

	// Select body security from the transport cipher. This must match what we
	// write into the request header and what we use for the body AEAD.
	security := securityAES128GCM
	if t := p.Transport; t != nil {
		switch strings.ToLower(t.Cipher) {
		case "auto", "aes-128-gcm", "":
			security = securityAES128GCM
		case "chacha20-poly1305", "chacha20-ietf-poly1305":
			security = securityChaCha20Poly1305
		case "none":
			security = securityNone
		default:
			security = securityAES128GCM
		}
	}

	// Build the request header body.
	headerBuf, requestBodyKey, requestBodyIV, responseAuth, err := buildVMessAEADHeaderBody(host, port, byte(security))
	if err != nil {
		return nil, err
	}

	// Seal the AEAD header.
	sealedHeader := sealVMessAEADHeader(cmdKey, headerBuf)

	// Dial the node.
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("vmess: dial %s: %w", addr, err)
	}

	// Write the sealed header.
	if _, err := raw.Write(sealedHeader); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("vmess: write header: %w", err)
	}

	// Read + verify the AEAD response header.
	if err := readVMessAEADResponse(raw, requestBodyKey, requestBodyIV, responseAuth); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("vmess: response header: %w", err)
	}

	// Derive response body key/IV.
	responseBodyKey := sha256.Sum256(requestBodyKey[:])
	responseBodyIV := sha256.Sum256(requestBodyIV[:])

	// Wrap the raw conn with the chunk-stream body cipher.
	body := newVMessBodyConn(raw, requestBodyKey[:], requestBodyIV[:], responseBodyKey[:16], responseBodyIV[:16], security)
	return body, nil
}

// --- VMess AEAD internals ----------------------------------------------------

// Security type codes (v2fly SecurityType).
const (
	securityNone             = 0x00
	securityAES128GCM        = 0x03
	securityChaCha20Poly1305 = 0x05
)

// KDF salt constants (v2fly proxy/vmess/aead/consts.go).
const (
	kdfSaltConstVMessAEADKDF                    = "VMess AEAD KDF"
	kdfSaltConstAuthIDEncryptionKey             = "AES Auth ID Encryption"
	kdfSaltConstVMessHeaderPayloadLengthAEADKey = "VMess Header AEAD Key_Length"
	kdfSaltConstVMessHeaderPayloadLengthAEADIV  = "VMess Header AEAD Nonce_Length"
	kdfSaltConstVMessHeaderPayloadAEADKey       = "VMess Header AEAD Key"
	kdfSaltConstVMessHeaderPayloadAEADIV        = "VMess Header AEAD Nonce"
	kdfSaltConstAEADRespHeaderLenKey            = "AEAD Resp Header Len Key"
	kdfSaltConstAEADRespHeaderLenIV             = "AEAD Resp Header Len IV"
	kdfSaltConstAEADRespHeaderPayloadKey        = "AEAD Resp Header Key"
	kdfSaltConstAEADRespHeaderPayloadIV         = "AEAD Resp Header IV"
)

// vmessCmdKey returns the 16-byte command key = MD5(UUID).
// (v2fly MemoryAccount.ID.CmdKey() = md5(id.Bytes()).)
func vmessCmdKey(uuid [16]byte) [16]byte {
	sum := md5Sum(uuid[:])
	var k [16]byte
	copy(k[:], sum[:])
	return k
}

// vmessHMacCreator mirrors v2fly's nested HMAC chain. Each path component
// becomes the key of a new HMAC whose hash function is the parent's Create().
type vmessHMacCreator struct {
	parent *vmessHMacCreator
	value  []byte
}

func (h *vmessHMacCreator) create() hash.Hash {
	if h.parent == nil {
		return hmac.New(sha256.New, h.value)
	}
	return hmac.New(h.parent.create, h.value)
}

// vmessKDF derives keying material per the v2fly KDF construction.
// root salt = KDFSaltConstVMessAEADKDF, then each path string wraps the
// parent HMAC. Finally, HMAC over the input key.
func vmessKDF(key []byte, path ...string) []byte {
	hc := &vmessHMacCreator{value: []byte(kdfSaltConstVMessAEADKDF)}
	for _, p := range path {
		hc = &vmessHMacCreator{value: []byte(p), parent: hc}
	}
	h := hc.create()
	h.Write(key)
	return h.Sum(nil)
}

// vmessKDF16 returns the first 16 bytes of vmessKDF.
func vmessKDF16(key []byte, path ...string) []byte {
	r := vmessKDF(key, path...)
	return r[:16]
}

// vmessCreateAuthID builds the 16-byte AES-ECB-encrypted authID block.
// Layout: [time 8B BE][rand 4B][crc32 4B], encrypted with AES-128-ECB keyed by
// KDF16(cmdKey, "AES Auth ID Encryption").
func vmessCreateAuthID(cmdKey [16]byte, nowUnix int64) [16]byte {
	var buf [16]byte
	binary.BigEndian.PutUint64(buf[0:8], uint64(nowUnix))
	_, _ = io.ReadFull(rand.Reader, buf[8:12]) // 4 random bytes
	crc := crc32.ChecksumIEEE(buf[:12])
	binary.BigEndian.PutUint32(buf[12:16], crc)

	encKey := vmessKDF16(cmdKey[:], kdfSaltConstAuthIDEncryptionKey)
	block, _ := aes.NewCipher(encKey)
	var out [16]byte
	block.Encrypt(out[:], buf[:])
	return out
}

// sealVMessAEADHeader seals the request header per the v2fly wire layout.
// Output: [authID 16][sealed length 18][connectionNonce 8][sealed payload N+16].
func sealVMessAEADHeader(cmdKey [16]byte, header []byte) []byte {
	authID := vmessCreateAuthID(cmdKey, time.Now().Unix())

	var connectionNonce [8]byte
	_, _ = io.ReadFull(rand.Reader, connectionNonce[:])

	// Length block: 2-byte BE length of header, sealed with AES-128-GCM
	// over (KDF16(cmdKey, lenKey, authID, nonce), KDF(cmdKey, lenIV, authID, nonce)[:12]),
	// AAD = authID.
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(header)))

	lenKey := vmessKDF16(cmdKey[:], kdfSaltConstVMessHeaderPayloadLengthAEADKey, string(authID[:]), string(connectionNonce[:]))
	lenIV := vmessKDF(cmdKey[:], kdfSaltConstVMessHeaderPayloadLengthAEADIV, string(authID[:]), string(connectionNonce[:]))[:12]
	lenBlock, _ := aes.NewCipher(lenKey)
	lenAEAD, _ := cipher.NewGCM(lenBlock)
	sealedLen := lenAEAD.Seal(nil, lenIV, lenBuf[:], authID[:]) // 2 + 16 = 18 bytes

	// Payload block: header, sealed with AES-128-GCM over
	// (KDF16(cmdKey, payKey, authID, nonce), KDF(cmdKey, payIV, authID, nonce)[:12]),
	// AAD = authID.
	payKey := vmessKDF16(cmdKey[:], kdfSaltConstVMessHeaderPayloadAEADKey, string(authID[:]), string(connectionNonce[:]))
	payIV := vmessKDF(cmdKey[:], kdfSaltConstVMessHeaderPayloadAEADIV, string(authID[:]), string(connectionNonce[:]))[:12]
	payBlock, _ := aes.NewCipher(payKey)
	payAEAD, _ := cipher.NewGCM(payBlock)
	sealedPayload := payAEAD.Seal(nil, payIV, header, authID[:]) // len + 16 bytes

	out := make([]byte, 0, 16+18+8+len(sealedPayload))
	out = append(out, authID[:]...)
	out = append(out, sealedLen...)
	out = append(out, connectionNonce[:]...)
	out = append(out, sealedPayload...)
	return out
}

// buildVMessAEADHeaderBody builds the plaintext request header body and the
// per-request body key/IV + response auth byte.
//
// Layout (verified against v2ray-core encoding/client.go EncodeRequestHeader):
//
//	version(1)=0x01 + requestBodyIV(16) + requestBodyKey(16) + responseAuth(1) +
//	options(1)=0x05 (ChunkStream|GlobalPadding) +
//	security|padding(1) + reserved(1)=0 + command(1)=0x01 +
//	port(2 BE) + addr + padding(paddingLen) + fnv1a(4)
//
// Returns the header bytes, the random requestBodyKey/IV used to derive the body
// AEADs, and the random responseAuth byte the server must echo back.
func buildVMessAEADHeaderBody(host string, port int, security byte) (hdr []byte, requestBodyKey, requestBodyIV [16]byte, responseAuth byte, err error) {
	// Random material: requestBodyKey, requestBodyIV, responseAuth.
	_, _ = io.ReadFull(rand.Reader, requestBodyKey[:])
	_, _ = io.ReadFull(rand.Reader, requestBodyIV[:])
	var authByte [1]byte
	_, _ = io.ReadFull(rand.Reader, authByte[:])
	responseAuth = authByte[0]

	// Random padding length 0..15 (v2fly dice.Roll(16)).
	var padLenByte [1]byte
	_, _ = io.ReadFull(rand.Reader, padLenByte[:])
	paddingLen := int(padLenByte[0] % 16)

	var b []byte
	b = append(b, 0x01) // version
	b = append(b, requestBodyIV[:]...)
	b = append(b, requestBodyKey[:]...)
	b = append(b, responseAuth)
	b = append(b, 0x05) // options: ChunkStream | GlobalPadding
	b = append(b, (byte(paddingLen)<<4)|security)
	b = append(b, 0x00) // reserved
	b = append(b, 0x01) // command: TCP

	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], uint16(port))
	b = append(b, portBuf[:]...)

	// Address.
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			b = append(b, 0x01) // ipv4
			b = append(b, v4...)
		} else {
			b = append(b, 0x03) // ipv6
			b = append(b, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return hdr, requestBodyKey, requestBodyIV, responseAuth, fmt.Errorf("host too long")
		}
		b = append(b, 0x02) // domain
		b = append(b, byte(len(host)))
		b = append(b, host...)
	}

	// Padding.
	if paddingLen > 0 {
		pad := make([]byte, paddingLen)
		_, _ = io.ReadFull(rand.Reader, pad)
		b = append(b, pad...)
	}

	// FNV-1a 32 checksum over everything so far.
	fnv1a := fnv.New32a()
	_, _ = fnv1a.Write(b)
	checksum := fnv1a.Sum32()
	var csBuf [4]byte
	binary.BigEndian.PutUint32(csBuf[:], checksum)
	b = append(b, csBuf[:]...)

	return b, requestBodyKey, requestBodyIV, responseAuth, nil
}

// readVMessAEADResponse reads and verifies the server's AEAD response header.
// On success the 4-byte plaintext response header has been consumed and the
// connection is positioned at the start of the response body.
//
// Response format (verified against v2ray-core encoding/client.go
// DecodeResponseHeader, isAEAD branch):
//
//	[sealed length 18B]   AES-128-GCM(KDF16(respBodyKey, "AEAD Resp Header Len Key"), KDF(respBodyIV, "AEAD Resp Header Len IV")[:12], [len 2BE], AAD=nil)
//	[sealed payload N+16] AES-128-GCM(KDF16(respBodyKey, "AEAD Resp Header Key"),  KDF(respBodyIV, "AEAD Resp Header IV")[:12],  payload,    AAD=nil)
//
// Where respBodyKey = sha256(reqBodyKey)[:16], respBodyIV = sha256(reqBodyIV)[:16].
// The 4-byte plaintext payload is [responseAuth][options][cmdID][dataLen]; we
// only verify responseAuth matches.
func readVMessAEADResponse(r io.Reader, requestBodyKey, requestBodyIV [16]byte, expectedResponseAuth byte) error {
	respBodyKey := sha256.Sum256(requestBodyKey[:])
	respBodyIV := sha256.Sum256(requestBodyIV[:])
	rk := respBodyKey[:16]
	rv := respBodyIV[:16]

	// Length block.
	var sealedLen [18]byte
	if _, err := io.ReadFull(r, sealedLen[:]); err != nil {
		return fmt.Errorf("read len: %w", err)
	}
	lenKey := vmessKDF16(rk, kdfSaltConstAEADRespHeaderLenKey)
	lenIV := vmessKDF(rv, kdfSaltConstAEADRespHeaderLenIV)[:12]
	lenBlock, err := aes.NewCipher(lenKey)
	if err != nil {
		return err
	}
	lenAEAD, err := cipher.NewGCM(lenBlock)
	if err != nil {
		return err
	}
	plainLen, err := lenAEAD.Open(nil, lenIV, sealedLen[:], nil)
	if err != nil {
		return fmt.Errorf("open len: %w", err)
	}
	if len(plainLen) != 2 {
		return fmt.Errorf("bad len plaintext: %d", len(plainLen))
	}
	payloadLen := int(binary.BigEndian.Uint16(plainLen))
	if payloadLen < 4 {
		return fmt.Errorf("response payload too short: %d", payloadLen)
	}

	// Payload block.
	sealedPayload := make([]byte, payloadLen+16)
	if _, err := io.ReadFull(r, sealedPayload); err != nil {
		return fmt.Errorf("read payload: %w", err)
	}
	payKey := vmessKDF16(rk, kdfSaltConstAEADRespHeaderPayloadKey)
	payIV := vmessKDF(rv, kdfSaltConstAEADRespHeaderPayloadIV)[:12]
	payBlock, err := aes.NewCipher(payKey)
	if err != nil {
		return err
	}
	payAEAD, err := cipher.NewGCM(payBlock)
	if err != nil {
		return err
	}
	plainPayload, err := payAEAD.Open(nil, payIV, sealedPayload, nil)
	if err != nil {
		return fmt.Errorf("open payload: %w", err)
	}
	// First byte must equal the responseAuth we sent.
	if plainPayload[0] != expectedResponseAuth {
		return fmt.Errorf("response auth mismatch: got %#x want %#x", plainPayload[0], expectedResponseAuth)
	}
	return nil
}

// --- Body chunk-stream -------------------------------------------------------

// vmessBodyConn wraps a net.Conn with the VMess AEAD chunk-stream body cipher
// on both directions. Each chunk:
//
//	[length 2BE + 16B tag][payload N + 16B tag]
//
// Length and payload are each sealed by an AEAD keyed with the body key, using
// a per-chunk nonce that is the body IV with the first 2 bytes used as a
// big-endian counter (see GenerateChunkNonce in encoding/client.go).
type vmessBodyConn struct {
	net.Conn
	security int
	wKey     []byte
	wIV      []byte
	wAEAD    cipher.AEAD
	wCount   uint16
	rKey     []byte
	rIV      []byte
	rAEAD    cipher.AEAD
	rCount   uint16
	// Pending decrypted response bytes not yet read by the caller.
	rBuf []byte
}

// generateChacha20Poly1305Key derives the 32-byte key used by the
// chacha20-poly1305 body AEAD, matching v2fly's GenerateChacha20Poly1305Key:
// md5(key) concatenated with the raw key. Despite its 32-byte width, this is NOT
// sha256(key) — the v2ray MD5+key construction is the wire-correct one.
func generateChacha20Poly1305Key(key []byte) []byte {
	md5sum := md5.Sum(key)
	return append(md5sum[:], key...)
}

// newVMessBodyConn wraps c with the VMess AEAD chunk-stream body cipher keyed by
// reqKey/reqIV (request direction) and respKey/respIV (response direction). The
// security selects the AEAD construction (AES-128-GCM, ChaCha20-Poly1305, or
// none). For chacha20-poly1305 the key is first transformed via
// GenerateChacha20Poly1305Key, which is md5(key) concatenated with the raw key
// (the v2fly convention — NOT sha256).
func newVMessBodyConn(c net.Conn, reqKey, reqIV, respKey, respIV []byte, security int) *vmessBodyConn {
	bc := &vmessBodyConn{
		Conn:     c,
		security: security,
		wKey:     append([]byte(nil), reqKey...),
		wIV:      append([]byte(nil), reqIV...),
		rKey:     append([]byte(nil), respKey...),
		rIV:      append([]byte(nil), respIV...),
	}
	// Build the body AEADs once. For chacha20-poly1305, the key must be
	// transformed via GenerateChacha20Poly1305Key: md5(key) + key (32 bytes).
	switch security {
	case securityAES128GCM:
		wb, _ := aes.NewCipher(bc.wKey)
		bc.wAEAD, _ = cipher.NewGCM(wb)
		rb, _ := aes.NewCipher(bc.rKey)
		bc.rAEAD, _ = cipher.NewGCM(rb)
	case securityChaCha20Poly1305:
		wk := generateChacha20Poly1305Key(bc.wKey)
		bc.wAEAD, _ = chacha20poly1305.New(wk)
		rk := generateChacha20Poly1305Key(bc.rKey)
		bc.rAEAD, _ = chacha20poly1305.New(rk)
	case securityNone:
		// No body encryption; chunks are still length-framed but with no tag.
		// We implement this as plain length-prefixed frames with no AEAD.
	}
	return bc
}

// chunkNonce returns a fresh 12-byte nonce: copy of iv with the first 2 bytes
// set to the given counter (matching GenerateChunkNonce in v2ray encoding).
func chunkNonce(iv []byte, count uint16) []byte {
	c := append([]byte(nil), iv...)
	binary.BigEndian.PutUint16(c[:2], count)
	return c[:12]
}

// Write implements io.Writer. The plaintext is split into chunks of at most
// maxChunkPayload bytes, each sealed with its own AEAD authenticator.
const (
	maxChunkPayload = 16 * 1024 // 16384
	tagSize         = 16
)

// Write splits p into AEAD chunks of at most maxChunkPayload bytes and writes
// each [sealed length 18B][sealed payload N+16B] frame to the underlying conn.
// The chunk counter is incremented per frame. The total number of plaintext
// bytes accepted is returned; a mid-frame error returns the partial count.
func (c *vmessBodyConn) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > maxChunkPayload {
			n = maxChunkPayload
		}
		chunk := p[:n]
		if err := c.writeChunk(chunk); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

// writeChunk seals a single payload frame and writes it to the conn. The length
// block (2-byte BE) and the payload are each sealed with the write-direction
// AEAD under the same per-chunk nonce (chunkNonce(wIV, wCount)). After writing,
// wCount is advanced. When security is "none" the frame is plain
// length-prefixed bytes with no tag.
func (c *vmessBodyConn) writeChunk(payload []byte) error {
	var sealedLen []byte
	var sealedPayload []byte
	if c.security == securityNone {
		// Plain length framing, no AEAD.
		var lb [2]byte
		binary.BigEndian.PutUint16(lb[:], uint16(len(payload)))
		if _, err := c.Conn.Write(lb[:]); err != nil {
			return err
		}
		_, err := c.Conn.Write(payload)
		return err
	}
	// Length block: 2-byte BE length, sealed with the body AEAD, nonce =
	// chunkNonce(wIV, wCount), AAD = nil.
	var lb [2]byte
	binary.BigEndian.PutUint16(lb[:], uint16(len(payload)))
	sealedLen = c.wAEAD.Seal(nil, chunkNonce(c.wIV, c.wCount), lb[:], nil)
	// Payload block: payload sealed with the same AEAD and same nonce.
	sealedPayload = c.wAEAD.Seal(nil, chunkNonce(c.wIV, c.wCount), payload, nil)
	c.wCount++

	// Write length + payload together.
	out := make([]byte, 0, len(sealedLen)+len(sealedPayload))
	out = append(out, sealedLen...)
	out = append(out, sealedPayload...)
	_, err := c.Conn.Write(out)
	return err
}

// Read implements io.Reader. We decrypt response chunks lazily.
func (c *vmessBodyConn) Read(p []byte) (int, error) {
	if len(c.rBuf) == 0 {
		if err := c.fillReadBuffer(); err != nil {
			return 0, err
		}
	}
	n := copy(p, c.rBuf)
	c.rBuf = c.rBuf[n:]
	return n, nil
}

// fillReadBuffer decrypts the next response chunk into c.rBuf. The length and
// payload blocks are each opened with the read-direction AEAD under the same
// per-chunk nonce (chunkNonce(rIV, rCount)); rCount is advanced after the chunk.
// An empty payload (length 0) is the server's end-of-stream marker: the counter
// is advanced and io.EOF is returned so io.Copy drains cleanly.
func (c *vmessBodyConn) fillReadBuffer() error {
	if c.security == securityNone {
		var lb [2]byte
		if _, err := io.ReadFull(c.Conn, lb[:]); err != nil {
			return err
		}
		l := int(binary.BigEndian.Uint16(lb[:]))
		if l == 0 {
			// Empty chunk: the server's end-of-stream marker.
			return io.EOF
		}
		buf := make([]byte, l)
		if _, err := io.ReadFull(c.Conn, buf); err != nil {
			return err
		}
		c.rBuf = buf
		return nil
	}
	// Length block: 18 bytes.
	var sealedLen [18]byte
	if _, err := io.ReadFull(c.Conn, sealedLen[:]); err != nil {
		return err
	}
	plainLen, err := c.rAEAD.Open(nil, chunkNonce(c.rIV, c.rCount), sealedLen[:], nil)
	if err != nil {
		return fmt.Errorf("vmess body: open len: %w", err)
	}
	if len(plainLen) != 2 {
		return fmt.Errorf("vmess body: bad len plaintext: %d", len(plainLen))
	}
	l := int(binary.BigEndian.Uint16(plainLen))
	if l == 0 {
		// Empty chunk: just advance the counter and signal EOF.
		c.rCount++
		return io.EOF
	}
	// Payload block: l + 16 bytes.
	sealedPayload := make([]byte, l+tagSize)
	if _, err := io.ReadFull(c.Conn, sealedPayload); err != nil {
		return err
	}
	plainPayload, err := c.rAEAD.Open(nil, chunkNonce(c.rIV, c.rCount), sealedPayload, nil)
	if err != nil {
		return fmt.Errorf("vmess body: open payload: %w", err)
	}
	c.rCount++
	c.rBuf = plainPayload
	return nil
}

// --- Helpers (UUID, MD5) -----------------------------------------------------

// parseUUID parses the standard 8-4-4-4-12 hex form (with or without dashes)
// into 16 bytes.
func parseUUID(s string) ([16]byte, error) {
	var u [16]byte
	clean := strings.ReplaceAll(s, "-", "")
	if len(clean) != 32 {
		return u, fmt.Errorf("uuid: bad length %d", len(clean))
	}
	for i := 0; i < 16; i++ {
		hi, lo := clean[i*2], clean[i*2+1]
		h, err1 := hexVal(hi)
		l, err2 := hexVal(lo)
		if err1 != nil || err2 != nil {
			return u, fmt.Errorf("uuid: bad hex")
		}
		u[i] = h<<4 | l
	}
	return u, nil
}

// hexVal converts a single hex character (0-9, a-f, A-F) to its 4-bit value.
// An invalid byte yields an error.
func hexVal(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, fmt.Errorf("bad hex")
}

// md5Sum returns the MD5 digest of b. Used for the VMess cmdKey (md5(uuid)).
func md5Sum(b []byte) [16]byte {
	return md5.Sum(b)
}
