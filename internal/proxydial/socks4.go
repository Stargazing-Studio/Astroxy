package proxydial

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// socks4Dialer implements the SOCKS4 / SOCKS4a client handshake: CONNECT to an
// IPv4 target (SOCKS4) or to a hostname (SOCKS4a, by sending a non-IP 0.0.0.x
// address and appending the hostname). Go's net/http does not support socks4://
// proxy URLs (only http/https/socks5/socks5h), so SOCKS4 nodes must be probed
// and forwarded through this handshake rather than via http.Transport.
type socks4Dialer struct{}

// Dial dials target through the SOCKS4 node p, returning a ready-to-use tunnel.
func (d *socks4Dialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("socks4: bad target %q: %w", target, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("socks4: bad port %q", portStr)
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	dialer := net.Dialer{}
	if dl, ok := ctx.Deadline(); ok {
		dialer.Timeout = time.Until(dl)
	}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("socks4: dial %s: %w", addr, err)
	}

	// Build the CONNECT request: VN CD DSTPORT DSTIP USERID\0 [HOST\0 for 4a].
	var req []byte
	req = append(req, 0x04, 0x01) // SOCKS version, CONNECT
	var pbuf [2]byte
	binary.BigEndian.PutUint16(pbuf[:], uint16(port))
	req = append(req, pbuf[:]...)

	var ipBytes []byte
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			ipBytes = v4
		}
	}
	if ipBytes != nil {
		req = append(req, ipBytes...)
		req = append(req, 0x00) // empty userid
	} else {
		// SOCKS4a: invalid IP 0.0.0.x (last octet non-zero) signals a hostname.
		req = append(req, 0x00, 0x00, 0x00, 0x01)
		req = append(req, 0x00) // empty userid
		req = append(req, []byte(host)...)
		req = append(req, 0x00)
	}

	if _, err := raw.Write(req); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("socks4: write request: %w", err)
	}
	// Bound the reply read. io.ReadFull does not honor ctx, so a node that
	// accepts the request but never replies would hang a worker forever. If the
	// caller set a deadline, use it; otherwise apply a 30s fallback so a silent
	// non-responsive server is reaped rather than holding a worker indefinitely
	// (mirrors anytls's 15s fallback; socks4 has no TLS layer so 30s is ample).
	if dl, ok := ctx.Deadline(); ok {
		_ = raw.SetReadDeadline(dl)
	} else {
		_ = raw.SetReadDeadline(time.Now().Add(30 * time.Second))
	}
	// Reply: VN CD DSTPORT(2) DSTIP(4).
	rep := make([]byte, 8)
	if _, err := io.ReadFull(raw, rep); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("socks4: read reply: %w", err)
	}
	// The deadline above was only meant to bound the handshake reply read. Clear
	// it before returning the tunnel so a long-lived forward relay (entry layer's
	// pipe) is not killed 30s (or at the ctx deadline) into the relay. anytls
	// does the same with defer SetReadDeadline(time.Time{}).
	_ = raw.SetReadDeadline(time.Time{})
	if rep[1] != 0x5a {
		_ = raw.Close()
		return nil, fmt.Errorf("socks4: connect rejected 0x%02x", rep[1])
	}
	return raw, nil
}
