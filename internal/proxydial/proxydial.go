// Package proxydial implements per-scheme proxy-client handshakes so the
// checker (probe) and the entry listener (forward) share one implementation.
// Each scheme exposes a Dial that returns a net.Conn already handshaken with
// the node and addressed to the requested target, so the caller can read/write
// it as a plain tunnel.
//
// Supported schemes (see New for the switch):
//   - ss:        shadowsocks AEAD cipher + framing, via
//     github.com/shadowsocks/go-shadowsocks2 (Apache-2.0). This is the only
//     external crypto dependency; the rest are in-package or stdlib.
//   - vmess:     VMess AEAD client over raw TCP (v2fly v2ray-core v5.4.1+
//     wire layout). Legacy AES-128-CFB headers are NOT used: every public v2fly
//     server built since 2022 enforces AEAD, so a legacy-only client would
//     falsely mark healthy nodes dead. ws/grpc/h2/http transports return
//     ErrUnsupported (they layer an outer HTTP/2 framing this package does not
//     replicate; nodes still import and re-emit into Clash subscriptions). See
//     vmess.go for the full wire layout.
//   - vless:     raw UUID auth + optional XTLS vision flow, in-package. TLS is
//     forged with utls (github.com/refraction-networking/utls, BSD-3) so the
//     ClientHello matches a real-browser fingerprint (chrome/firefox/safari/…)
//     instead of Go's default. VLESS + reality is fully implemented: the
//     X25519-ECDH + HKDF-SHA256 + AES-256-GCM auth blob is sealed into the TLS
//     1.3 session_id and the server is authenticated via HMAC-SHA512 over the
//     leaf cert (see vless.go dialReality). ws/grpc/h2/http return
//     ErrUnsupported.
//   - trojan:    TLS + SHA224 password auth, in-package.
//   - anytls:    TLS 1.3 + session-multiplexed frames, in-package (stdlib
//     crypto/tls, ALPN "anytls").
//   - hysteria2: hy2 over QUIC + TLS 1.3 (ALPN "hysteria"), in-package on top
//     of github.com/quic-go/quic-go (MIT). Salamander obfuscation is fully
//     implemented as a net.PacketConn wrapper layered between the UDP socket
//     and quic.Transport (no apernet/hysteria code vendored).
//   - tuic:      TUIC v5 over QUIC + TLS 1.3 (ALPN "tuic"), in-package on top
//     of quic-go. Authenticate + TCP-CONNECT frames are implemented; UDP relay
//     is not (not needed for a connectivity probe).
//   - socks4:    SOCKS4/SOCKS4a CONNECT handshake, in-package.
//
// HTTP/HTTPS/SOCKS5 are NOT handled here: they go through the standard
// http.Transport (net/http supports http/https/socks5/socks5h proxy URLs),
// which the checker's realDoer and the entry listener use directly. SOCKS4 is
// not supported by net/http, so it lives in this package.
//
// Concurrency: each Dial returns an independent net.Conn; dialers hold no
// shared mutable state and are safe for concurrent use. The QUIC-based dialers
// (hy2/tuic) create a per-call UDP socket + QUIC connection that is torn down
// on Close, so callers MUST close the returned conn to avoid leaking sockets
// (the checker's probe path closes promptly and sets DisableKeepAlives to
// avoid exhausting the OS ephemeral port pool under high concurrency).
//
// Dependencies: model (Proxy + scheme constants). The only third-party imports
// are go-shadowsocks2 (ss AEAD), refraction-networking/utls (vless TLS
// fingerprint + reality) and quic-go (hy2 + tuic).
package proxydial

import (
	"context"
	"errors"
	"net"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// Dialer dials a target through a proxy node, returning a net.Conn that is
// already handshaken with the node and addressed to target (host:port). Bytes
// written to / read from the conn flow through the node to / from the target.
type Dialer interface {
	// Dial returns a tunnel to target established through p. The caller owns
	// the conn and must close it.
	Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error)
}

// ErrUnsupported is returned for schemes/protransports this package does not
// implement (e.g. vmess/vless over grpc/h2, or QUIC-based hy2/tuic without a
// QUIC stack). Callers treat this as a soft failure — the node fails the probe
// with a clear reason rather than a false-alive verdict.
var ErrUnsupported = errors.New("proxydial: scheme/transport not supported")

// New returns the per-scheme dialer for p. It returns (nil, ErrUnsupported) for
// schemes handled elsewhere (http/socks) or for transports this package does
// not implement, so callers can fall back to a best-effort path.
func New(p model.Proxy) (Dialer, error) {
	switch p.Scheme {
	case model.SchemeSS:
		return &ssDialer{}, nil
	case model.SchemeVMess:
		return &vmessDialer{}, nil
	case model.SchemeVLESS:
		return &vlessDialer{}, nil
	case model.SchemeTrojan:
		return &trojanDialer{}, nil
	case model.SchemeSocks4:
		return &socks4Dialer{}, nil
	case model.SchemeHysteria2:
		return &hysteria2Dialer{}, nil
	case model.SchemeAnyTLS:
		return &anyTLSDialer{}, nil
	case model.SchemeTUIC:
		return &tuicDialer{}, nil
	default:
		return nil, ErrUnsupported
	}
}

// Forwardable reports whether the in-process forwarder (the entry listener and
// the /api/distribute selector) can actually speak node p's scheme/transport.
// HTTP/HTTPS/SOCKS5/SOCKS4 are always forwardable (they go through net/http or
// the in-package socks4 dialer). ss/vmess/trojan are forwardable when New
// returns a dialer — i.e. the scheme is implemented. The QUIC-based / non-tcp
// schemes (vless over ws/grpc, hysteria2, anytls, tuic) are NOT forwardable
// in-process: the entry tcpForwarder speaks only raw TCP and New-style stream
// dialers, so exposing such a node to a client would hand it a connection that
// immediately fails. This is the single source of truth shared by
// cmd/astroxy's storeNodeSource (the entry selector) and the /api/distribute
// candidate filter so both paths agree on what the pool can actually forward.
//
// Note: New does not validate the transport — vmess-over-ws succeeds here (the
// ws/grpc guard lives inside vmessDialer.Dial, not New). This mirrors the
// existing entry-service behaviour: a vmess-over-ws node passes the forwardable
// check and is only rejected at forward time. Callers that need a stricter
// probe should use the checker, not this predicate.
func Forwardable(p model.Proxy) bool {
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5, model.SchemeSocks4:
		return true
	case model.SchemeSS, model.SchemeVMess, model.SchemeTrojan:
		_, err := New(p)
		return err == nil
	default:
		return false
	}
}
