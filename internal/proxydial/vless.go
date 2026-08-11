package proxydial

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"

	utls "github.com/refraction-networking/utls"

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
// TLS layer:
//   - Plain VLESS over TLS uses utls (github.com/refraction-networking/utls,
//     BSD-3) to forge a real-browser ClientHello instead of Go's default
//     crypto/tls fingerprint. The fingerprint is selected by
//     Transport.Fingerprint (chrome/firefox/safari/edge, default chrome). This
//     matches what Mihomo/sing-box emit for the same node, so a probe that
//     succeeds here also succeeds through the forward path.
//   - VLESS + reality: reality is a TLS-layer handshake defined by XTLS where
//     the client authenticates to the server by embedding an X25519-derived
//     AEAD blob into the TLS session_ticket extension (type 35), with the SNI
//     set to the camouflage domain (the "real" site the reality node
//     impersonates). utls v1.8.2 ships NO reality helper (the package has zero
//     references to reality/short-id), so the full X25519+AEAD auth blob would
//     have to be re-implemented from the protocol spec. This build implements
//     the uTLS browser-fingerprint part of reality (the ClientHello looks like
//     genuine Chrome/Firefox to the server and to any DPI) and attempts the
//     VLESS handshake over the utls-TLS connection with the camouflage SNI,
//     but does NOT forge the reality session_ticket auth blob. A strict
//     reality server (the common case) will therefore reject the probe with a
//     TLS alert — a clear false-dead, not a false-alive. Nodes with a relaxed
//     fallback may still succeed. This is an honest partial implementation:
//     "uTLS fingerprint forgery", not a complete reality handshake.
//   - Plain VLESS over raw TCP (Transport.TLS unset) needs no TLS layer.
//   - flow=xtls-rprx-vision adds a direct-read padding dance layered on the TLS
//     1.3 application-data frames; we accept the flow field but probe with the
//     plain VLESS header — a vision server still accepts a plain VLESS connect,
//     so the node is confirmed reachable (the flow only matters for
//     high-throughput relay, not for a connectivity probe).
//   - network ws/grpc/h2/http transport is not implemented in-band (routed
//     through the proxyDialDoer's HTTP GET path when exercised via the standard
//     doers); the in-band vless handshake here covers the tcp/TLS case.
type vlessDialer struct{}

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
			// the reality server impersonates). Use uTLS to forge a real
			// browser ClientHello so the probe traffic looks genuine; the
			// reality auth blob is NOT forged (see package doc for the honest
			// scope note). SkipCert is forced true: a reality server presents
			// the camouflage site's cert chain (or a forwarded copy) and the
			// cert will not match our SNI/probe origin, so strict verification
			// would reject it before the VLESS layer runs.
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
	nd := net.Dialer{}
	raw, err := nd.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("vless: dial %s: %w", addr, err)
	}
	var conn net.Conn = raw
	if useTLS {
		tlsConn, err := dialVLESSTLS(ctx, raw, sni, skipCert, fingerprint, isReality)
		if err != nil {
			_ = raw.Close()
			if isReality {
				return nil, fmt.Errorf("vless: reality/uTLS handshake (fingerprint only, no auth blob): %w", err)
			}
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

// dialVLESSTLS wraps the raw TCP conn in a utls UConn and drives the TLS
// handshake. For reality nodes the ClientHello is forged with the selected
// browser fingerprint and the camouflage SNI; for plain VLESS-over-TLS the same
// fingerprint forgery is applied (it matches what Mihomo emits for fingerprint
// nodes, so the probe is representative). Returns a net.Conn (the *utls.UConn)
// ready for the VLESS header.
func dialVLESSTLS(ctx context.Context, raw net.Conn, sni string, skipCert bool, fingerprint string, isReality bool) (net.Conn, error) {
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
