package proxydial

import (
	"context"
	"fmt"
	"net"
	"strconv"

	shadowsocks "github.com/shadowsocks/go-shadowsocks2/core"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// ssDialer implements ss (AEAD ciphers: aes-128-gcm, aes-256-gcm,
// chacha20-ietf-poly1305) via go-shadowsocks2. The ss client protocol is:
//   1. TCP connect to the node.
//   2. The first write emits a random salt; the cipher is AEAD and the
//      framing is length-prefixed AEAD records handled by shadowaead.NewConn.
//   3. The first application bytes are the SOCKS target address (atyp+addr+port).
// After that, the conn is a plain duplex tunnel.
type ssDialer struct{}

// Dial dials target through the ss node p. The cipher is taken from
// p.Transport.Cipher (set by the source parsers); the password is p.Password.
// Cipher defaults to aes-256-gcm when unset.
func (d *ssDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	cipher := "aes-256-gcm"
	if t := p.Transport; t != nil && t.Cipher != "" {
		cipher = t.Cipher
	}
	ciph, err := shadowsocks.PickCipher(cipher, nil, p.Password)
	if err != nil {
		return nil, fmt.Errorf("ss: %w", err)
	}
	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("ss: bad target %q: %w", target, err)
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("ss: dial %s: %w", addr, err)
	}
	conn := ciph.StreamConn(raw)
	// Write the SOCKS target address so the node connects upstream.
	atyp, addrBuf, err := socksAddr(host, portStr)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ss: encode addr: %w", err)
	}
	hdr := append([]byte{atyp}, addrBuf...)
	if _, err := conn.Write(hdr); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ss: write addr: %w", err)
	}
	return conn, nil
}
