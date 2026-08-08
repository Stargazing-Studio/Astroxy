package proxydial

import (
	"context"
	"fmt"
	"net"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// hysteria2Dialer implements the Hysteria 2 (hy2) client protocol: a QUIC +
// TLS 1.3 connection to the node, a protobuf ClientHello auth frame carrying
// the password, then a target address frame, after which the conn is a raw
// duplex tunnel.
//
// hy2 is QUIC-based and so requires a QUIC stack (the standard library does
// not provide one). Two paths were considered:
//  1. vendor github.com/apernet/hysteria2 — its license could NOT be verified
//     from this environment (GitHub and the Go module proxy are network-blocked
//     here), and the project's license hygiene forbids dependencies whose
//     license cannot be confirmed as permissive (MIT/Apache-2.0/BSD). So this
//     path is rejected.
//  2. implement in-package on github.com/quic-go/quic-go (MIT) — but quic-go is
//     not currently a dependency and cannot be fetched from this environment
//     (proxy.golang.org is unreachable), so it cannot be added here.
//
// Until a QUIC stack is available and any third-party hy2 library's license is
// confirmed permissive, Dial returns ErrUnsupported. This keeps hy2 nodes
// importable and re-emitted faithfully into Clash subscriptions (Mihomo speaks
// hy2), while in-process probe/forward is skipped rather than falsely marking
// the node alive. The Clash/v2 parsers, dedup priority and Clash builder all
// handle hy2, so a fetched hy2 node still round-trips end-to-end as a usable
// subscription node.
type hysteria2Dialer struct{}

// Dial dials target through the hy2 node p.
func (d *hysteria2Dialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	_ = ctx
	_ = p
	_ = target
	return nil, fmt.Errorf("%w: hysteria2 (in-process QUIC client unavailable in this environment; use Clash/Mihomo subscription)", ErrUnsupported)
}
