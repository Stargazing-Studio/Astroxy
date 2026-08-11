package proxydial

import (
	"context"
	"fmt"
	"net"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// tuicDialer is the TUIC v5 client. TUIC runs over QUIC, which the standard
// library does not provide; the only realistic QUIC stack is quic-go (MIT), but
// it cannot be fetched from this environment (proxy.golang.org unreachable), so
// an in-package QUIC client is not implementable here.
//
// Until a QUIC stack is available, Dial returns ErrUnsupported. TUIC nodes are
// still importable, dedup-prioritized and re-emitted faithfully into Clash
// subscriptions (Mihomo speaks tuic); only the in-process probe/forward is
// skipped. The node fails its probe with a clear reason rather than a
// false-alive verdict. See proxydial.go's package doc.
type tuicDialer struct{}

// Dial dials target through the tuic node p.
func (d *tuicDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	_ = ctx
	_ = p
	_ = target
	return nil, fmt.Errorf("%w: tuic (in-process QUIC client unavailable in this environment; use Clash/Mihomo subscription)", ErrUnsupported)
}
