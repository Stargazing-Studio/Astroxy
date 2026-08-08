package proxydial

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// trojanDialer implements the trojan protocol: a TLS connection to the node,
// then a hex(SHA224(password)) line followed by CRLF, then the SOCKS target
// address, then raw relay. We use the SNI parsed in B1 (Transport.SNI), falling
// back to the node Host. SkipCertVerify is honored for nodes using self-signed
// certs (common in trojan). TLS is mandatory for trojan.
type trojanDialer struct{}

// Dial dials target through the trojan node p.
func (d *trojanDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("trojan: bad target %q: %w", target, err)
	}
	sni := p.Host
	skipCert := false
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			sni = t.SNI
		}
		skipCert = t.SkipCert
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("trojan: dial %s: %w", addr, err)
	}
	tlsCfg := &tls.Config{ServerName: sni, InsecureSkipVerify: skipCert, MinVersion: tls.VersionTLS12}
	tlsConn := tls.Client(raw, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("trojan: tls handshake: %w", err)
	}
	// Trojan request: hex(SHA224(password))\r\n + CMD + ATYP + ADDR + PORT + \r\n
	// CMD 0x01 = TCP CONNECT (the only command we use for entry/probe).
	sum := sha256.Sum224([]byte(p.Password))
	hash := hex.EncodeToString(sum[:])
	atyp, addrBuf, err := socksAddr(host, portStr)
	if err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("trojan: encode addr: %w", err)
	}
	line := []byte(hash)
	line = append(line, '\r', '\n')
	line = append(line, 0x01) // CMD: CONNECT
	line = append(line, atyp)
	line = append(line, addrBuf...)
	line = append(line, '\r', '\n')
	if _, err := tlsConn.Write(line); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("trojan: write header: %w", err)
	}
	return tlsConn, nil
}
