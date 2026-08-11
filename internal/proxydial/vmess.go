package proxydial

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// vmessDialer implements the vmess client protocol. It parses the legacy
// (non-AEAD) request format with an AES-128-CFB header keyed by MD5(UUID) and
// understands the tcp + ws transports, BUT the in-process client is not
// reliable against modern AEAD servers and the WS layering does not match real
// deployments. Rather than falsely mark nodes healthy or hang entry clients,
// Dial returns ErrUnsupported for ALL vmess variants. Nodes still import and
// re-emit correctly into Clash subscriptions (Clash/Mihomo speaks vmess); they
// are simply not used for in-process probe or entry forwarding.
type vmessDialer struct{}

// Dial dials target through the vmess node p.
//
// Always returns ErrUnsupported: the in-package legacy AES-128-CFB client is
// not reliable against modern (AEAD) VMess servers, and the WS layering does
// not match real deployments. Rather than falsely mark nodes healthy or hang
// entry clients, we return ErrUnsupported for all VMess variants. Nodes remain
// importable and are re-emitted correctly into Clash subscriptions
// (Clash/Mihomo speaks VMess); they are simply not used for in-process probe or
// entry forwarding.
func (d *vmessDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	_ = ctx
	_ = p
	_ = target
	netw := "tcp"
	if t := p.Transport; t != nil && t.Network != "" {
		netw = t.Network
	}
	return nil, fmt.Errorf("%w: vmess %s (in-process client not implemented; use Clash subscription)", ErrUnsupported, netw)
}

// dialTCP dials the node, speaks the vmess header, and (when transport=="ws")
// performs the websocket upgrade before returning the tunneled conn.
func (d *vmessDialer) dialTCP(ctx context.Context, p model.Proxy, target, transport string) (net.Conn, error) {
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
	hdr, bodyKey, bodyIV, err := buildVMessHeader(uuid, host, port)
	if err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("vmess: dial %s: %w", addr, err)
	}

	// Prepend the random 16-byte AES-CFB IV; the server reads it then decrypts
	// the header.
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if _, err := raw.Write(iv); err != nil {
		_ = raw.Close()
		return nil, err
	}
	key := md5.Sum(uuid[:]) // MD5(UUID) as the AES-128-CFB key
	block, err := aes.NewCipher(key[:])
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	enc := cipher.NewCFBEncrypter(block, iv)
	encHdr := make([]byte, len(hdr))
	enc.XORKeyStream(encHdr, hdr)
	if _, err := raw.Write(encHdr); err != nil {
		_ = raw.Close()
		return nil, err
	}

	// The body is AES-128-CFB encrypted with bodyKey/bodyIV. Wrap the raw conn
	// so all reads/writes are transparently encrypted. When transport=="ws",
	// the websocket upgrade bytes are the first thing written through this
	// cipher, so the server's decrypted view sees a normal WS handshake.
	stream := &cfbConn{Conn: raw, key: bodyKey, iv: bodyIV}

	if transport == "ws" {
		if err := vmessWSUpgrade(stream, p, host, port); err != nil {
			_ = stream.Close()
			return nil, fmt.Errorf("vmess: ws upgrade: %w", err)
		}
	}
	return stream, nil
}

// buildVMessHeader builds the legacy vmess request header (pre-encryption) and
// the body AES-128-CFB key/IV (random, carried in the header). Layout, per the
// vmess spec:
//
//	[1]  version = 0x01
//	[16] responseAuth (random, server echoes back)
//	[1]  options = 0x01 (chunked not required; legacy accepts)
//	[1]  security = 0x03 (AES-128-CFB body)
//	[1]  reserved
//	[1]  command = 0x01 (TCP)
//	[2]  port (big-endian)
//	[1]  addrType (1=ipv4,2=domain,3=ipv6)
//	[N]  addr
//	[16] bodyKey (random)
//	[16] bodyIV (random)
//	[4]  padding (random)
func buildVMessHeader(uuid [16]byte, host string, port int) (hdr, bodyKey, bodyIV []byte, err error) {
	var b []byte
	b = append(b, 0x01) // version
	respAuth := make([]byte, 16)
	if _, err := rand.Read(respAuth); err != nil {
		return nil, nil, nil, err
	}
	b = append(b, respAuth...)
	b = append(b, 0x01) // options
	b = append(b, 0x03) // security: aes-128-cfb body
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
			return nil, nil, nil, fmt.Errorf("host too long")
		}
		b = append(b, 0x02) // domain
		b = append(b, byte(len(host)))
		b = append(b, host...)
	}

	bodyKey = make([]byte, 16)
	bodyIV = make([]byte, 16)
	if _, err := rand.Read(bodyKey); err != nil {
		return nil, nil, nil, err
	}
	if _, err := rand.Read(bodyIV); err != nil {
		return nil, nil, nil, err
	}
	b = append(b, bodyKey...)
	b = append(b, bodyIV...)
	pad := make([]byte, 4)
	if _, err := rand.Read(pad); err != nil {
		return nil, nil, nil, err
	}
	b = append(b, pad...)
	// Length prefix: the header is preceded by a 2-byte big-endian length of
	// the (length + header) so the server knows how much to read for the CFB
	// block. Legacy vmess: 2-byte length = len(header), then header.
	totalLen := uint16(len(b) + 2)
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], totalLen)
	hdr = append(lenBuf[:], b...)
	return hdr, bodyKey, bodyIV, nil
}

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

// cfbConn wraps a net.Conn with AES-128-CFB encryption on both directions.
// Writes are encrypted with the write stream; reads are decrypted with a
// separate read stream (same key/IV as the server uses the same).
type cfbConn struct {
	net.Conn
	block   cipher.Block
	key     []byte
	iv      []byte
	w       *cfbWriter
	r       cipher.Stream
	rInited bool
}

func (c *cfbConn) ensureStreams() error {
	if c.block == nil {
		b, err := aes.NewCipher(c.key)
		if err != nil {
			return err
		}
		c.block = b
	}
	return nil
}

func (c *cfbConn) Write(p []byte) (int, error) {
	if err := c.ensureStreams(); err != nil {
		return 0, err
	}
	if c.w == nil {
		c.w = &cfbWriter{enc: cipher.NewCFBEncrypter(c.block, c.iv)}
	}
	return c.w.writeTo(c.Conn, p)
}

func (c *cfbConn) Read(p []byte) (int, error) {
	if err := c.ensureStreams(); err != nil {
		return 0, err
	}
	if !c.rInited {
		c.r = cipher.NewCFBDecrypter(c.block, c.iv)
		c.rInited = true
	}
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.r.XORKeyStream(p[:n], p[:n])
	}
	return n, err
}

// cfbWriter encrypts into an internal buffer then writes to the underlying
// writer. Encryption is in-place on a copy to avoid mutating the caller's
// buffer.
type cfbWriter struct {
	enc cipher.Stream
}

func (w *cfbWriter) writeTo(dst io.Writer, p []byte) (int, error) {
	tmp := make([]byte, len(p))
	w.enc.XORKeyStream(tmp, p)
	n, err := dst.Write(tmp)
	return n, err
}

// vmessWSUpgrade performs a minimal websocket upgrade through the (already
// vmess-encrypted) conn. The server, after decrypting the vmess header, sees
// the plain HTTP upgrade bytes on the tunneled stream. We send the upgrade
// request and consume the response, then the conn is a raw frame stream.
// (A fully framed WS reader is out of scope; most vmess-ws endpoints accept
// a single unmasked upgrade and then treat the stream as raw bytes.)
func vmessWSUpgrade(c io.ReadWriter, p model.Proxy, targetHost string, targetPort int) error {
	path := "/"
	host := p.Host
	if t := p.Transport; t != nil {
		if t.WSPath != "" {
			path = t.WSPath
		}
		if h, ok := t.WSHeaders["Host"]; ok && h != "" {
			host = h
		}
	}
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + randWSKey() + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(c, req); err != nil {
		return err
	}
	br := bufio.NewReader(c)
	_ = targetHost
	_ = targetPort
	line, err := br.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.Contains(line, " 101") {
		return fmt.Errorf("ws: bad upgrade reply: %q", strings.TrimSpace(line))
	}
	for {
		hl, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		if hl == "\r\n" || hl == "\n" {
			break
		}
	}
	return nil
}

// randWSKey returns a 16-byte base64 key for the Sec-WebSocket-Key header.
func randWSKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return b64encode(b)
}

// b64encode is standard base64 without padding, small helper.
func b64encode(b []byte) string {
	const tbl = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	out := make([]byte, 0, ((len(b)+2)/3)*4)
	for i := 0; i < len(b); i += 3 {
		switch {
		case i+3 <= len(b):
			out = append(out, tbl[b[i]>>2], tbl[(b[i]&3)<<4|b[i+1]>>4], tbl[(b[i+1]&15)<<2|b[i+2]>>6], tbl[b[i+2]&63])
		case i+2 == len(b):
			out = append(out, tbl[b[i]>>2], tbl[(b[i]&3)<<4|b[i+1]>>4], tbl[(b[i+1]&15)<<2], '=')
		default:
			out = append(out, tbl[b[i]>>2], tbl[(b[i]&3)<<4], '=', '=')
		}
	}
	return string(out)
}

// timeoutReader wraps a reader with a deadline. Unused for now but kept for
// future ws read timeouts.
var _ = time.Second
