package proxydial

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/quic-go/quicvarint"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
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
// Salamander obfuscation is NOT implemented: it requires wrapping the UDP
// packet conn with a per-packet XOR stream keyed by sha256(obfs-password),
// which diverges from the standard quic-go transport plumbing. Free hy2 nodes
// rarely use obfs, so nodes with Transport.Obfs set attempt a plain connection
// and are flagged as obfs-unsupported in the error path if auth fails.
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
	if udpAddr.IP == nil {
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
		obfsNote := ""
		if p.Transport != nil && p.Transport.Obfs != "" {
			obfsNote = " (node uses obfs=" + p.Transport.Obfs + ", which is unsupported)"
		}
		return nil, fmt.Errorf("hysteria2: auth failed: status %d%s", resp.StatusCode, obfsNote)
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
func hy2RandPad(min, max int) []byte {
	var b [1]byte
	_, _ = rand.Read(b[:])
	n := min + int(b[0])%(max-min+1)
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
	pktConn net.PacketConn
}

func (c *hysteria2Conn) Read(p []byte) (int, error)  { return c.stream.Read(p) }
func (c *hysteria2Conn) Write(p []byte) (int, error) { return c.stream.Write(p) }

func (c *hysteria2Conn) Close() error {
	_ = c.stream.Close()
	_ = c.qconn.CloseWithError(0, "")
	_ = c.tr.Close()
	return c.pktConn.Close()
}

func (c *hysteria2Conn) LocalAddr() net.Addr  { return c.qconn.LocalAddr() }
func (c *hysteria2Conn) RemoteAddr() net.Addr { return c.qconn.RemoteAddr() }

func (c *hysteria2Conn) SetDeadline(t time.Time) error      { return c.stream.SetDeadline(t) }
func (c *hysteria2Conn) SetReadDeadline(t time.Time) error  { return c.stream.SetReadDeadline(t) }
func (c *hysteria2Conn) SetWriteDeadline(t time.Time) error { return c.stream.SetWriteDeadline(t) }
