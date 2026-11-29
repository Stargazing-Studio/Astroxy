package proxydial

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/quic-go/quicvarint"
	"golang.org/x/crypto/blake2b"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

// hysteria2Dialer implements the Hysteria 2 (hy2) client protocol on top of
// github.com/quic-go/quic-go (MIT). This is an independent in-package
// implementation of the hy2 wire protocol — no apernet/hysteria code is
// vendored; only the protocol (a QUIC + TLS 1.3 tunnel with an HTTP/3-style
// auth frame) is reproduced here.
//
// Wire overview (see apernet/hysteria2 docs/protocol for the authoritative
// spec, used here as a protocol reference only):
//  1. QUIC dial to the node host:port. TLS 1.3, ALPN = "hysteria". A local UDP
//     socket is the QUIC packet conn. QUIC datagrams are enabled (hy2 uses
//     them for UDP relay) and a 10s keepalive is set.
//  2. Auth (HTTP/3 style): a POST to https://hysteria/auth with headers
//     Hysteria-Auth = password and Hysteria-CC-RX = 0. The server replies with
//     status 233 on success; anything else is an auth failure. The
//     Hysteria-UDP response header carries the negotiated UDP relay MTU
//     (ignored for TCP probing).
//  3. TCP CONNECT: open a bidirectional QUIC stream and write the TCP request
//     frame: varint(0x401) + varint(addrLen) + SOCKS addr (atyp+addr+port) +
//     varint(padLen) + random padding (64-512 bytes).
//  4. TCP response: status byte (0 = ok, 1 = error) + varint(msgLen) + msg +
//     varint(padLen) + padding. Non-zero status is surfaced as an error.
//  5. The QUIC stream is now a duplex tunnel to the target; it is returned
//     wrapped as a net.Conn that closes the stream + QUIC conn + UDP socket.
//
// Salamander obfuscation is implemented as a net.PacketConn wrapper
// (salamanderPacketConn) layered between the UDP socket and quic.Transport.
// When Transport.Obfs == "salamander" and a password is set, every outbound
// QUIC packet is obfuscated (8-byte random salt prepended; payload XOR'd with
// blake2b.Sum256(PSK||salt)) and every inbound packet is deobfuscated, so the
// QUIC stack is transparently carried over an obfuscated UDP link. This is
// the same wire format as apernet/hysteria's extras/obfs/salamander.go,
// reproduced independently here (no upstream code is vendored). Free hy2 nodes
// without obfs take the plain path unchanged.
// Bandwidth hints (Up/Down), port hopping (Ports) and FastOpen are ignored for
// probing — they only affect throughput shaping, not connectivity.
type hysteria2Dialer struct{}

// hy2 protocol constants.
const (
	hy2ALPN          = "hysteria"
	hy2AuthURL       = "https://hysteria/auth"
	hy2AuthStatus    = 233 // hy2's bespoke success status (not a standard HTTP code)
	hy2TCPRequestCmd = 0x401
	hy2TCPStatusOK   = 0
	hy2TCPStatusErr  = 1 // any non-zero status byte is a server-side error
	hy2KeepAlive     = 10 * time.Second
	hy2IdleTimeout   = 30 * time.Second
	hy2StreamWindow  = 8 * 1024 * 1024 // 8 MB
	hy2PadMin        = 64
	hy2PadMax        = 512

	// hy2ObfsSalamander is the salamander obfuscation type name as it appears
	// in Transport.Obfs (the Clash/mihomo "obfs" field for hy2 nodes).
	hy2ObfsSalamander = "salamander"
)

// salamander obfuscation constants (see apernet/hysteria extras/obfs/salamander.go).
const (
	smPSKMinLen = 4               // minimum obfs-password length
	smSaltLen   = 8               // per-packet random salt length
	smKeyLen    = blake2b.Size256 // 32 — blake2b-256 output
)

// Dial dials target through the hy2 node p.
func (d *hysteria2Dialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("hysteria2: bad target %q: %w", target, err)
	}
	if p.Port <= 0 {
		return nil, fmt.Errorf("hysteria2: bad port %d", p.Port)
	}
	if p.Host == "" {
		return nil, fmt.Errorf("hysteria2: empty host")
	}

	sni := p.Host
	skipCert := false
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			sni = t.SNI
		}
		skipCert = t.SkipCert
	}

	udpAddr := &net.UDPAddr{IP: net.ParseIP(p.Host), Port: p.Port}
	if policy := netguard.FromContext(ctx); policy != nil {
		var err error
		udpAddr, err = policy.UDPAddr(ctx, p.Host, p.Port)
		if err != nil {
			return nil, err
		}
	} else if udpAddr.IP == nil {
		// p.Host is a domain name (common for free nodes), not a literal IP.
		// Resolve it before QUIC dial — quic.Transport.DialEarly needs a
		// *net.UDPAddr, not a hostname.
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, p.Host)
		if err != nil {
			return nil, fmt.Errorf("hysteria2: resolve %s: %w", p.Host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("hysteria2: no addresses for %s", p.Host)
		}
		udpAddr = &net.UDPAddr{IP: ips[0].IP, Port: p.Port, Zone: ips[0].Zone}
	}
	pktConn, err := net.ListenPacket("udp", "")
	if err != nil {
		return nil, fmt.Errorf("hysteria2: listen udp: %w", err)
	}

	// Salamander obfuscation: if the node advertises salamander obfs with a
	// password, wrap the UDP packet conn so every QUIC packet on the wire is
	// XOR-obfuscated with blake2b.Sum256(PSK||salt). This is transparent to
	// quic-go, which still sees a net.PacketConn. An empty/short PSK falls
	// back to a plain connection (and will fail auth against an obfs server,
	// surfacing a clean error rather than a false-alive).
	if p.Transport != nil && p.Transport.Obfs == hy2ObfsSalamander && len(p.Transport.ObfsPassword) >= smPSKMinLen {
		wrapped, werr := wrapSalamander(pktConn, []byte(p.Transport.ObfsPassword))
		if werr != nil {
			_ = pktConn.Close()
			return nil, fmt.Errorf("hysteria2: salamander: %w", werr)
		}
		pktConn = wrapped
	}

	tlsCfg := &tls.Config{
		ServerName:         sni,
		InsecureSkipVerify: skipCert,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{hy2ALPN},
	}
	quicCfg := &quic.Config{
		EnableDatagrams:            true,
		KeepAlivePeriod:            hy2KeepAlive,
		MaxIdleTimeout:             hy2IdleTimeout,
		InitialStreamReceiveWindow: hy2StreamWindow,
		MaxStreamReceiveWindow:     hy2StreamWindow,
	}

	tr := &quic.Transport{Conn: pktConn}
	qconn, err := tr.DialEarly(ctx, udpAddr, tlsCfg, quicCfg)
	if err != nil {
		_ = pktConn.Close()
		_ = tr.Close()
		return nil, fmt.Errorf("hysteria2: quic dial %s: %w", net.JoinHostPort(p.Host, strconv.Itoa(p.Port)), err)
	}

	// Auth via HTTP/3 RoundTrip. The Dial callback hands the already-established
	// QUIC conn to the http3 transport so it does not open a second one.
	rt := &http3.Transport{
		TLSClientConfig: tlsCfg,
		QUICConfig:      quicCfg,
		Dial: func(ctx context.Context, addr string, tlsCfg *tls.Config, cfg *quic.Config) (*quic.Conn, error) {
			return qconn, nil
		},
	}
	req, err := hy2NewAuthRequest(ctx, p.Password)
	if err != nil {
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("hysteria2: build auth request: %w", err)
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("hysteria2: auth roundtrip: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != hy2AuthStatus {
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("hysteria2: auth failed: status %d", resp.StatusCode)
	}

	// TCP CONNECT frame.
	stream, err := qconn.OpenStreamSync(ctx)
	if err != nil {
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("hysteria2: open stream: %w", err)
	}
	frame, err := hy2TCPRequestFrame(host, portStr)
	if err != nil {
		_ = stream.Close()
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("hysteria2: encode target: %w", err)
	}
	if _, err := stream.Write(frame); err != nil {
		_ = stream.Close()
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("hysteria2: write tcp request: %w", err)
	}
	if err := hy2ReadTCPResponse(stream); err != nil {
		_ = stream.Close()
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("hysteria2: tcp response: %w", err)
	}

	return &hysteria2Conn{
		stream:  stream,
		qconn:   qconn,
		tr:      tr,
		rt:      rt,
		pktConn: pktConn,
	}, nil
}

// hy2NewAuthRequest builds the POST /auth request carrying the hy2 auth
// headers: Hysteria-Auth (password), Hysteria-CC-RX (0) and Hysteria-Padding
// (256-2048 random alphanumeric chars).
func hy2NewAuthRequest(ctx context.Context, password string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hy2AuthURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Hysteria-Auth", password)
	req.Header.Set("Hysteria-CC-RX", "0")
	req.Header.Set("Hysteria-Padding", string(hy2RandPad(256, 2048)))
	return req, nil
}

// hy2RandPad returns n random alphanumeric bytes where n is in [min, max].
// Two random bytes are used so the range can exceed 256 values.
func hy2RandPad(min, max int) []byte {
	var b [2]byte
	_, _ = rand.Read(b[:])
	n := min + int(binary.BigEndian.Uint16(b[:]))%(max-min+1)
	out := make([]byte, n)
	_, _ = rand.Read(out)
	for i := range out {
		out[i] = hy2PadAlphabet[int(out[i])%len(hy2PadAlphabet)]
	}
	return out
}

var hy2PadAlphabet = []byte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")

// hy2TCPRequestFrame builds the hy2 TCP request frame:
//
//	varint(0x401) + varint(addrLen) + SOCKSAddr(atyp+addr+port) + varint(padLen) + padding
//
// The address is the SOCKS atyp+addr+port encoding (reusing the package's
// socksAddr helper). Padding is 64-512 random alphanumeric bytes.
func hy2TCPRequestFrame(host, port string) ([]byte, error) {
	atyp, addrBuf, err := socksAddr(host, port)
	if err != nil {
		return nil, err
	}
	// Full SOCKS address: atyp + addr body.
	socks := make([]byte, 0, 1+len(addrBuf))
	socks = append(socks, atyp)
	socks = append(socks, addrBuf...)

	pad := hy2RandPad(hy2PadMin, hy2PadMax)

	// Pre-size: cmd(<=8) + addrLen(<=8) + addr + padLen(<=8) + pad.
	buf := make([]byte, 0, 8+8+len(socks)+8+len(pad))
	buf = quicvarint.Append(buf, hy2TCPRequestCmd)
	buf = quicvarint.Append(buf, uint64(len(socks)))
	buf = append(buf, socks...)
	buf = quicvarint.Append(buf, uint64(len(pad)))
	buf = append(buf, pad...)
	return buf, nil
}

// hy2TCPResponseMaxMsgLen is the maximum accepted TCP-response message length.
// The hy2 wire format encodes msgLen and padLen as QUIC varints (up to 2^62),
// but a real hy2 server never sends more than a short error string or a few
// hundred bytes of padding. A malicious or buggy server announcing a huge
// length would otherwise drive make([]byte, msgLen) into OOM. 65535 is far
// above any legitimate value yet small enough to never threaten the process.
const hy2TCPResponseMaxMsgLen = 65535

// hy2ReadTCPResponse reads the TCP response frame:
//
//	status[1] + varint(msgLen) + msg + varint(padLen) + padding
//
// status != 0 is an error carrying msg.
func hy2ReadTCPResponse(r io.Reader) error {
	br := quicvarint.NewReader(r)
	// Status byte is a single raw byte, not a varint.
	status, err := br.ReadByte()
	if err != nil {
		return fmt.Errorf("read status: %w", err)
	}
	msgLen, err := quicvarint.Read(br)
	if err != nil {
		return fmt.Errorf("read msg len: %w", err)
	}
	if msgLen > hy2TCPResponseMaxMsgLen {
		return fmt.Errorf("server: tcp response msg length %d exceeds limit %d", msgLen, hy2TCPResponseMaxMsgLen)
	}
	if msgLen > 0 {
		msg := make([]byte, msgLen)
		if _, err := io.ReadFull(br, msg); err != nil {
			return fmt.Errorf("read msg: %w", err)
		}
		if status != hy2TCPStatusOK {
			return fmt.Errorf("server: %s", string(msg))
		}
	}
	padLen, err := quicvarint.Read(br)
	if err != nil {
		return fmt.Errorf("read pad len: %w", err)
	}
	if padLen > hy2TCPResponseMaxMsgLen {
		return fmt.Errorf("server: tcp response pad length %d exceeds limit %d", padLen, hy2TCPResponseMaxMsgLen)
	}
	if padLen > 0 {
		pad := make([]byte, padLen)
		if _, err := io.ReadFull(br, pad); err != nil {
			return fmt.Errorf("read padding: %w", err)
		}
	}
	if status != hy2TCPStatusOK {
		return fmt.Errorf("status %d", status)
	}
	return nil
}

// hysteria2Conn wraps a QUIC stream as a net.Conn. Close tears down the stream,
// the QUIC connection, the QUIC transport and the underlying UDP socket so the
// probe leaves no lingering sockets (important on Windows where ephemeral port
// exhaustion causes false-deaths under high concurrency).
type hysteria2Conn struct {
	stream  *quic.Stream
	qconn   *quic.Conn
	tr      *quic.Transport
	rt      *http3.Transport
	pktConn net.PacketConn
}

func (c *hysteria2Conn) Read(p []byte) (int, error)  { return c.stream.Read(p) }
func (c *hysteria2Conn) Write(p []byte) (int, error) { return c.stream.Write(p) }

func (c *hysteria2Conn) Close() error {
	_ = c.stream.Close()
	_ = c.qconn.CloseWithError(0, "")
	_ = c.tr.Close()
	_ = c.rt.Close()
	return c.pktConn.Close()
}

func (c *hysteria2Conn) LocalAddr() net.Addr  { return c.qconn.LocalAddr() }
func (c *hysteria2Conn) RemoteAddr() net.Addr { return c.qconn.RemoteAddr() }

func (c *hysteria2Conn) SetDeadline(t time.Time) error      { return c.stream.SetDeadline(t) }
func (c *hysteria2Conn) SetReadDeadline(t time.Time) error  { return c.stream.SetReadDeadline(t) }
func (c *hysteria2Conn) SetWriteDeadline(t time.Time) error { return c.stream.SetWriteDeadline(t) }

// --- salamander obfuscation ---
//
// salamanderPacketConn is a net.PacketConn wrapper that applies the hy2
// salamander obfuscation to every packet. It sits between the UDP socket and
// quic.Transport: quic-go writes/reads plain QUIC packets, and on the wire each
// packet is [8-byte random salt][payload XOR'd with blake2b.Sum256(PSK||salt)].
//
// Wire format and key derivation match apernet/hysteria's
// extras/obfs/salamander.go (reproduced independently here; no upstream code
// is vendored). The obfuscation is length-preserving over the payload (only the
// 8-byte salt is added), so QUIC packet sizing/MTU logic is unaffected.
//
// ReadFrom uses an internal scratch buffer (readBuf) because the on-wire packet
// is 8 bytes longer than the deobfuscated payload quic-go expects — reading
// directly into quic-go's caller-supplied buffer would truncate the last 8
// bytes. writeBuf is reused across WriteTo calls for allocation-free obfuscation.
// Both buffers are guarded by mutexes so the conn is safe for concurrent use
// (quic-go reads and writes from separate goroutines).
type salamanderPacketConn struct {
	conn net.PacketConn
	psk  []byte

	readMu   sync.Mutex
	readBuf  []byte
	writeMu  sync.Mutex
	writeBuf []byte
}

// wrapSalamander wraps conn with salamander obfuscation using psk as the
// pre-shared key. psk must be at least smPSKMinLen (4) bytes. The returned conn
// is safe for concurrent use and owns the original conn (Close propagates).
func wrapSalamander(conn net.PacketConn, psk []byte) (net.PacketConn, error) {
	if len(psk) < smPSKMinLen {
		return nil, fmt.Errorf("salamander: PSK must be at least %d bytes (got %d)", smPSKMinLen, len(psk))
	}
	pskCopy := make([]byte, len(psk))
	copy(pskCopy, psk)
	return &salamanderPacketConn{
		conn:     conn,
		psk:      pskCopy,
		readBuf:  make([]byte, salamanderBufferSize),
		writeBuf: make([]byte, salamanderBufferSize),
	}, nil
}

// salamanderBufferSize is the max on-wire packet size the wrapper handles.
// QUIC packets are at most ~1500 bytes on standard MTU. Use 4096 to cover
// jumbo-frame networks (MTU up to 9000) without exceeding typical OS UDP send
// buffer limits (65535 caused wsasendto errors on Windows).
const salamanderBufferSize = 4096

// salamanderKey derives the per-packet key: blake2b.Sum256(PSK || salt).
// It constructs a fresh stack-local input buffer each call so concurrent
// obfuscate (WriteTo, holding writeMu) and deobfuscate (ReadFrom, holding
// readMu) calls never race on a shared buffer — the old keyInput field was
// written by both paths under different mutexes, a data race that corrupted
// the key under concurrent QUIC read/write and broke the handshake.
func (c *salamanderPacketConn) salamanderKey(salt []byte) [smKeyLen]byte {
	input := make([]byte, len(c.psk)+smSaltLen)
	copy(input, c.psk)
	copy(input[len(c.psk):], salt[:smSaltLen])
	return blake2b.Sum256(input)
}

// obfuscate writes the salamander-obfuscated form of in to out:
// out = salt(8) + in XOR key. Returns the number of bytes written (len(in)+8)
// or 0 if out is too small.
func (c *salamanderPacketConn) obfuscate(in, out []byte) int {
	outLen := len(in) + smSaltLen
	if len(out) < outLen {
		return 0
	}
	// 8-byte random salt. crypto/rand is used (not math/rand) so the salt is
	// unpredictable — a predictable salt would let an observer reconstruct the
	// key stream. Errors are treated as failure to obfuscate.
	if _, err := rand.Read(out[:smSaltLen]); err != nil {
		return 0
	}
	key := c.salamanderKey(out[:smSaltLen])
	for i, b := range in {
		out[i+smSaltLen] = b ^ key[i%smKeyLen]
	}
	return outLen
}

// deobfuscate writes the deobfuscated payload of in to out: it reads the salt
// from in[:8], derives the key, and XORs in[8:] into out. Returns the payload
// length (len(in)-8) or 0 if in is too short / out too small (a 0 return means
// "not a valid salamander packet" — the caller drops it and reads the next).
func (c *salamanderPacketConn) deobfuscate(in, out []byte) int {
	outLen := len(in) - smSaltLen
	if outLen <= 0 || len(out) < outLen {
		return 0
	}
	key := c.salamanderKey(in[:smSaltLen])
	for i, b := range in[smSaltLen:] {
		out[i] = b ^ key[i%smKeyLen]
	}
	return outLen
}

func (c *salamanderPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		c.readMu.Lock()
		n, addr, err := c.conn.ReadFrom(c.readBuf)
		if n <= 0 {
			c.readMu.Unlock()
			return n, addr, err
		}
		nn := c.deobfuscate(c.readBuf[:n], p)
		c.readMu.Unlock()
		if nn > 0 || err != nil {
			// A valid packet, or a read error — surface either way. If the
			// packet was not a valid salamander frame (nn == 0, no error), loop
			// and read the next packet rather than returning garbage.
			return nn, addr, err
		}
		// Invalid / too-short packet — try again.
	}
}

func (c *salamanderPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	c.writeMu.Lock()
	nn := c.obfuscate(p, c.writeBuf)
	if nn == 0 {
		c.writeMu.Unlock()
		return 0, fmt.Errorf("salamander: packet too large for obfuscation buffer (%d bytes)", len(p))
	}
	_, err := c.conn.WriteTo(c.writeBuf[:nn], addr)
	c.writeMu.Unlock()
	if err != nil {
		return 0, err
	}
	// Report the original (plaintext) length, not the on-wire length, so
	// quic-go's accounting is unaffected by the obfuscation.
	return len(p), nil
}

// Close delegates to the underlying conn. quic.Transport.Close does not close
// the wrapped conn, so this must propagate to release the UDP socket.
func (c *salamanderPacketConn) Close() error                      { return c.conn.Close() }
func (c *salamanderPacketConn) LocalAddr() net.Addr               { return c.conn.LocalAddr() }
func (c *salamanderPacketConn) SetDeadline(t time.Time) error     { return c.conn.SetDeadline(t) }
func (c *salamanderPacketConn) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }
func (c *salamanderPacketConn) SetWriteDeadline(t time.Time) error {
	return c.conn.SetWriteDeadline(t)
}
