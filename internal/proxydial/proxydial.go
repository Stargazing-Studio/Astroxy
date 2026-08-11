// Package proxydial implements per-scheme proxy-client handshakes for ss,
// vmess, vless and trojan so the checker (probe) and the entry listener (forward)
// share one implementation. Each scheme exposes a Dial that returns a net.Conn
// already handshaken with the node and addressed to the requested target, so
// the caller can read/write it as a plain tunnel.
//
// HTTP/HTTPS/SOCKS5 are handled in-process via the standard http.Transport
// (net/http supports http/https/socks5/socks5h proxy URLs). SOCKS4 is NOT
// supported by net/http, so it lives here alongside ss/vmess/vless/trojan.
//
// License notes:
//   - ss uses github.com/shadowsocks/go-shadowsocks2 (Apache-2.0) for AEAD
//     cipher + framing. This is the only external dependency added.
//   - vmess (legacy AES-128-CFB header), vless (raw UUID auth + optional XTLS
//     vision flow) and trojan (TLS + SHA224) are implemented in-package to keep
//     the dependency surface minimal and to avoid GPL-licensed clash-family
//     libraries.
//   - hysteria2 / tuic are QUIC-based and remain import/dedup-only: the QUIC
//     stack (quic-go, MIT) cannot be fetched from this environment, so their
//     Dial returns ErrUnsupported. Nodes still round-trip into Clash subs.
package proxydial

import (
	"context"
	"fmt"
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
var ErrUnsupported = fmt.Errorf("proxydial: scheme/transport not supported")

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
