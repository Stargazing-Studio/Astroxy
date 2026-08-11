package proxydial

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// vlessDialer implements the VLESS client protocol (see
// https://github.com/v2fly/v2ray-core/blob/master/docs/config/proxy/vless.md,
// used here as a protocol-spec reference; this is an independent in-package
// implementation — no third-party vless code is vendored).
//
// VLESS request header (sent after the TLS handshake, in cleartext over the TLS
// tunnel — VLESS itself adds no encryption, relying on TLS for secrecy):
//
//	[version:1 = 0x00]
//	[uuid:16]
//	[addonLen:1] [addon:addonLen]   // addons; we send none (addonLen = 0)
//	[command:1 = 0x01 (TCP CONNECT)]
//	[atyp:1] [addr] [port:2 BE]
//
// After the header the connection is a raw bidirectional relay to the target.
//
// Scope: plain VLESS over TLS (and plain VLESS over raw TCP when Transport.TLS
// is unset) is supported. Transports that need a QUIC stack (TUIC is separate)
// or a uTLS fingerprint are NOT supported here:
//   - VLESS + reality requires a uTLS client to forge a genuine browser
//     ClientHello (public-key/short-id are a TLS-extension handshake, not a
//     password). stdlib crypto/tls cannot do this, and the uTLS library cannot
//     be fetched from this environment. A reality node therefore fails the probe
//     with ErrUnsupported (clear reason, not a false-alive) — it still
//     round-trips into Clash subscriptions for Mihomo.
//   - VLESS + ws/grpc transport is routed through the proxyDialDoer's HTTP GET
//     path only when the node is exercised via the standard doers; the in-band
//     vless handshake here covers the tcp/TLS case (the dominant one).
//   - flow=xtls-rprx-vision adds a direct-read padding dance layered on the TLS
//     1.3 application-data frames. Implementing vision correctly without uTLS
//     is fragile; we accept the flow field but probe with the plain VLESS
//     header — a vision server still accepts a plain VLESS connect, so the node
//     is confirmed reachable (the flow only matters for high-throughput relay,
//     not for a connectivity probe).
type vlessDialer struct{}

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
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			sni = t.SNI
		}
		skipCert = t.SkipCert
		// reality nodes cannot be probed in-package (need uTLS); fail fast with
		// a clear reason instead of a bogus handshake.
		if t.PublicKey != "" {
			return nil, fmt.Errorf("%w: vless+reality (uTLS unavailable in this environment)", ErrUnsupported)
		}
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
	nd := net.Dialer{}
	raw, err := nd.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("vless: dial %s: %w", addr, err)
	}
	var conn net.Conn = raw
	if useTLS {
		tlsConn := tls.Client(raw, &tls.Config{
			ServerName:         sni,
			InsecureSkipVerify: skipCert,
			MinVersion:         tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = tlsConn.Close()
			return nil, fmt.Errorf("vless: tls handshake: %w", err)
		}
		conn = tlsConn
	}
	// VLESS request header.
	atyp, addrBuf, err := socksAddr(host, portStr)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("vless: encode addr: %w", err)
	}
	portN, _ := strconv.Atoi(portStr)
	hdr := make([]byte, 0, 1+16+1+1+1+len(addrBuf)+2)
	hdr = append(hdr, 0x00)    // version
	hdr = append(hdr, uuid...) // 16-byte uuid
	hdr = append(hdr, 0x00)    // addon length = 0
	hdr = append(hdr, 0x01)    // command: TCP CONNECT
	hdr = append(hdr, atyp)
	hdr = append(hdr, addrBuf...)
	var pbuf [2]byte
	binary.BigEndian.PutUint16(pbuf[:], uint16(portN))
	hdr = append(hdr, pbuf[:]...)
	if _, err := conn.Write(hdr); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("vless: write header: %w", err)
	}
	return conn, nil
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
