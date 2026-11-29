package proxydial

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/quicvarint"
)

// tuicDialer implements the TUIC v5 client protocol (see the TUIC specification
// at https://github.com/ItsPremiumName/tuic-protocol/blob/dev/tuic-protocol-v5.md,
// used here as a protocol-spec reference; this is an independent in-package
// implementation — no third-party tuic code is vendored).
//
// TUIC v5 runs on QUIC (TLS 1.3, ALPN "tuic"). Every protocol frame is prefixed
// with a QUIC varint TYPE, then the TYPE-specific payload:
//
//	Authenticate (TYPE=4): token_len(varint) + token + uuid_len(varint) + uuid
//	                       + password_len(varint) + password
//	Connect     (TYPE=1): atyp(1) + addr + port(2 BE)   [bidi stream]
//	Packet      (TYPE=2): UDP relay — not used for the TCP CONNECT probe
//	Dissociate  (TYPE=3): close a UDP association
//	Heartbeat   (TYPE=5): keepalive
//
// Dial flow (TCP CONNECT):
//  1. Open a UDP socket and dial the node over QUIC with a tuic ALPN + TLS 1.3.
//  2. Open a bidirectional stream and send the Authenticate frame (uuid from
//     p.Password, password from p.Username — the v2base64/clash parsers fold the
//     tuic uuid into Password and the tuic password into Username).
//  3. Open a second bidirectional stream and send the Connect frame carrying the
//     SOCKS-style target address (atyp+addr+port, via the shared socksAddr).
//     TUIC v5 has no Connect reply: once the frame is sent the stream is a
//     duplex tunnel to the target.
//
// The returned net.Conn wraps the Connect stream; Close cancels the stream and
// tears down the QUIC connection + UDP socket. This is enough for the checker's
// connectivity probe and the entry listener's forward path, both of which only
// need a single target tunnel per Dial.
type tuicDialer struct{}

// TUIC v5 frame TYPE values (a QUIC varint on the wire).
const (
	tuicTypeAuthenticate = 4
	tuicTypeConnect      = 1
	tuicTypePacket       = 2
	tuicTypeDissociate   = 3
	tuicTypeHeartbeat    = 5
)

// Dial dials target through the tuic node p.
func (d *tuicDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("tuic: bad target %q: %w", target, err)
	}
	if p.Password == "" {
		return nil, fmt.Errorf("tuic: empty uuid")
	}
	uuid, err := parseVLESSUUID(p.Password)
	if err != nil {
		return nil, fmt.Errorf("tuic: %w", err)
	}
	if p.Port <= 0 {
		return nil, fmt.Errorf("tuic: bad port %d", p.Port)
	}
	password := p.Username

	// p.Host may be a domain name (common for TUIC nodes) or a literal IP.
	// quic.Transport.Dial needs a *net.UDPAddr, so resolve domains first.
	var serverAddr *net.UDPAddr
	if policy := netguard.FromContext(ctx); policy != nil {
		var err error
		serverAddr, err = policy.UDPAddr(ctx, p.Host, p.Port)
		if err != nil {
			return nil, err
		}
	} else if ip := net.ParseIP(p.Host); ip != nil {
		serverAddr = &net.UDPAddr{IP: ip, Port: p.Port}
	} else {
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, p.Host)
		if err != nil {
			return nil, fmt.Errorf("tuic: resolve %s: %w", p.Host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("tuic: no addresses for %s", p.Host)
		}
		serverAddr = &net.UDPAddr{IP: ips[0].IP, Port: p.Port, Zone: ips[0].Zone}
	}

	sni := p.Host
	skipCert := false
	alpn := []string{"tuic"}
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			sni = t.SNI
		}
		skipCert = t.SkipCert
		if len(t.ALPN) > 0 {
			alpn = t.ALPN
		}
	}

	// One UDP socket per dial: simplest and most robust against the Windows
	// ephemeral-port exhaustion that bit the checker's high-concurrency probing.
	// Each probe owns its socket and closes it when the tunnel closes, so ports
	// are reclaimed promptly (QUIC keep-alives do not hold a socket after Close).
	pktConn, err := net.ListenPacket("udp", "")
	if err != nil {
		return nil, fmt.Errorf("tuic: listen udp: %w", err)
	}

	tlsCfg := &tls.Config{
		ServerName:         sni,
		InsecureSkipVerify: skipCert,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         alpn,
	}
	quicCfg := &quic.Config{
		MaxIdleTimeout:                 30 * time.Second,
		KeepAlivePeriod:                10 * time.Second,
		InitialStreamReceiveWindow:     8 * 1024 * 1024,
		MaxStreamReceiveWindow:         8 * 1024 * 1024,
		InitialConnectionReceiveWindow: 8 * 1024 * 1024,
		MaxConnectionReceiveWindow:     8 * 1024 * 1024,
		MaxIncomingStreams:             100,
		// Windows cannot set the Don't-Fragment bit, so path MTU discovery is
		// unavailable here. Disabling it avoids spurious handshake timeouts on
		// Windows; the cost is slightly oversized initial packets, acceptable for
		// a connectivity probe.
		DisablePathMTUDiscovery: true,
	}

	tr := &quic.Transport{Conn: pktConn}
	qconn, err := tr.Dial(ctx, serverAddr, tlsCfg, quicCfg)
	if err != nil {
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("tuic: quic dial %s: %w", serverAddr, err)
	}

	// Authenticate on the first bidirectional stream.
	authStream, err := qconn.OpenStreamSync(ctx)
	if err != nil {
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("tuic: open auth stream: %w", err)
	}
	if _, err := authStream.Write(buildTuicAuthenticate(uuid, []byte(password))); err != nil {
		_ = authStream.Close()
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("tuic: write auth: %w", err)
	}
	// Close the auth stream's send side: TUIC servers do not reply on it, and
	// leaving it half-open would leak a stream for the connection's lifetime.
	_ = authStream.Close()

	// Connect on a second bidirectional stream — this becomes the tunnel.
	connStream, err := qconn.OpenStreamSync(ctx)
	if err != nil {
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("tuic: open connect stream: %w", err)
	}
	atyp, addrBuf, err := socksAddr(host, portStr)
	if err != nil {
		_ = connStream.Close()
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("tuic: encode addr: %w", err)
	}
	if _, err := connStream.Write(buildTuicConnect(atyp, addrBuf)); err != nil {
		_ = connStream.Close()
		_ = qconn.CloseWithError(0, "")
		_ = tr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("tuic: write connect: %w", err)
	}

	return &tuicConn{
		stream:  connStream,
		qconn:   qconn,
		tr:      tr,
		pktConn: pktConn,
	}, nil
}

// buildTuicAuthenticate constructs the TUIC v5 Authenticate frame (TYPE=4) with
// an empty token:
//
//	TYPE(4) || token_len(0) || uuid_len(16) || uuid(16) || password_len || password
//
// uuid is length-prefixed per the v5 spec so a server can parse it generically.
func buildTuicAuthenticate(uuid, password []byte) []byte {
	buf := make([]byte, 0, 16+len(uuid)+len(password)+12)
	buf = quicvarint.Append(buf, tuicTypeAuthenticate)
	buf = quicvarint.Append(buf, 0) // token_len = 0 (no token)
	buf = quicvarint.Append(buf, uint64(len(uuid)))
	buf = append(buf, uuid...)
	buf = quicvarint.Append(buf, uint64(len(password)))
	buf = append(buf, password...)
	return buf
}

// buildTuicConnect constructs the TUIC v5 Connect frame (TYPE=1):
//
//	TYPE(1) || atyp(1) || addr || port(2 BE)
//
// addrBuf already contains addr+port (the layout produced by socksAddr), so the
// frame is TYPE + atyp + addrBuf.
func buildTuicConnect(atyp byte, addrBuf []byte) []byte {
	buf := make([]byte, 0, 2+len(addrBuf))
	buf = quicvarint.Append(buf, tuicTypeConnect)
	buf = append(buf, atyp)
	buf = append(buf, addrBuf...)
	return buf
}

// tuicConn wraps the TUIC Connect stream as a net.Conn. Close tears down the
// whole QUIC connection, the QUIC transport and the underlying UDP socket so
// resources (notably Windows ephemeral ports and the transport's background
// goroutines) are released promptly. The transport's goroutine leak if left
// open is why hy2's hysteria2Conn.Close closes tr — tuic must do the same.
type tuicConn struct {
	stream  *quic.Stream
	qconn   *quic.Conn
	tr      *quic.Transport
	pktConn net.PacketConn

	closeOnce sync.Once
}

func (c *tuicConn) Read(p []byte) (int, error)  { return c.stream.Read(p) }
func (c *tuicConn) Write(p []byte) (int, error) { return c.stream.Write(p) }

func (c *tuicConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		// Cancel the Connect stream (RESET_STREAM) so the server stops relaying
		// immediately, then close the QUIC connection, the QUIC transport (which
		// stops its background goroutines — hy2's hysteria2Conn.Close does the
		// same), and the UDP socket.
		c.stream.CancelWrite(0)
		_ = c.stream.Close()
		err = c.qconn.CloseWithError(0, "")
		_ = c.tr.Close()
		_ = c.pktConn.Close()
	})
	return err
}

func (c *tuicConn) LocalAddr() net.Addr  { return c.qconn.LocalAddr() }
func (c *tuicConn) RemoteAddr() net.Addr { return c.qconn.RemoteAddr() }

func (c *tuicConn) SetDeadline(t time.Time) error      { return c.stream.SetDeadline(t) }
func (c *tuicConn) SetReadDeadline(t time.Time) error  { return c.stream.SetReadDeadline(t) }
func (c *tuicConn) SetWriteDeadline(t time.Time) error { return c.stream.SetWriteDeadline(t) }
