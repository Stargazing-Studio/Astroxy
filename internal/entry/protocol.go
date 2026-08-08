package entry

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

// --- HTTP CONNECT ----------------------------------------------------------

// readCONNECTRequest parses a "CONNECT host:port HTTP/1.1" request from the
// client, consumes the trailing CRLF, and returns the target host:port. Only
// CONNECT is supported; other methods yield an error.
func readCONNECTRequest(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	parts := strings.SplitN(line, " ", 3)
	if len(parts) < 3 {
		return "", fmt.Errorf("malformed request: %q", line)
	}
	method, target := parts[0], parts[1]
	if !strings.EqualFold(method, "CONNECT") {
		return "", fmt.Errorf("unsupported method %q", method)
	}
	// Consume headers up to the blank line.
	for {
		hl, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		if hl == "\r\n" || hl == "\n" {
			break
		}
	}
	return target, nil
}

// --- SOCKS5 handshake ------------------------------------------------------

// socks5Handshake performs a no-auth SOCKS5 server handshake and returns the
// requested target host:port. It writes a success reply before returning so the
// forwarder can begin bridging.
func socks5Handshake(client net.Conn) (string, error) {
	br := bufio.NewReader(client)
	// Greeting: version, nmethods, methods.
	var ver [1]byte
	if _, err := io.ReadFull(br, ver[:]); err != nil {
		return "", err
	}
	if ver[0] != 0x05 {
		return "", errors.New("socks: not v5")
	}
	var nmethods [1]byte
	if _, err := io.ReadFull(br, nmethods[:]); err != nil {
		return "", err
	}
	methods := make([]byte, nmethods[0])
	if _, err := io.ReadFull(br, methods); err != nil {
		return "", err
	}
	// Select no-auth (0x00).
	if _, err := client.Write([]byte{0x05, 0x00}); err != nil {
		return "", err
	}

	// Request: ver, cmd, rsv, atyp, addr, port.
	var hdr [4]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return "", err
	}
	if hdr[0] != 0x05 {
		return "", errors.New("socks: bad request version")
	}
	if hdr[1] != 0x01 { // only CONNECT
		_ = writeSocksReply(client, 0x07) // command not supported
		return "", errors.New("socks: only CONNECT supported")
	}
	var host string
	switch hdr[3] {
	case 0x01: // IPv4
		var ip [4]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	case 0x03: // domain
		var ln [1]byte
		if _, err := io.ReadFull(br, ln[:]); err != nil {
			return "", err
		}
		dom := make([]byte, ln[0])
		if _, err := io.ReadFull(br, dom); err != nil {
			return "", err
		}
		host = string(dom)
	case 0x04: // IPv6
		var ip [16]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	default:
		_ = writeSocksReply(client, 0x08) // address type not supported
		return "", errors.New("socks: bad address type")
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(br, portBuf[:]); err != nil {
		return "", err
	}
	port := binary.BigEndian.Uint16(portBuf[:])
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))

	// Reply success: bind 0.0.0.0:0.
	if _, err := client.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return "", err
	}
	return target, nil
}

// writeSocksReply writes a SOCKS5 reply with the given code.
func writeSocksReply(client net.Conn, code byte) error {
	_, err := client.Write([]byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// --- bufConn / drainConn ---------------------------------------------------

// drainConn reads from the bufio.Reader (which wraps the same underlying conn
// and may have buffered bytes beyond the handshake) and writes/closes to the
// original Conn. Embedding net.Conn preserves Write/Close/Deadline for the
// forwarder.
type drainConn struct {
	r *bufio.Reader
	net.Conn
}

func (d *drainConn) Read(p []byte) (int, error) {
	return d.r.Read(p)
}

// --- default forwarder -----------------------------------------------------

// tcpForwarder dials the upstream node and bridges the client to the node,
// forwarding the original target. For HTTP/HTTPS/SOCKS5 nodes it performs the
// appropriate upstream handshake so the target is reached through the node; for
// ss/vmess/trojan it uses proxydial for a real protocol handshake. The returned
// counters are bytes flowing from / to the client.
type tcpForwarder struct {
	dialer Dialer
}

func (f *tcpForwarder) Forward(ctx context.Context, client net.Conn, node model.Proxy, target string) (uint64, uint64, error) {
	upstream, err := f.dialNode(ctx, node, target)
	if err != nil {
		return 0, 0, err
	}
	defer upstream.Close()
	return pipe(client, upstream)
}

// dialNode dials the upstream proxy and prepares it to reach target. For
// HTTP/HTTPS it issues a CONNECT through the node; for SOCKS5 it performs a
// client-side SOCKS5 handshake; for ss/vmess/trojan it uses the shared
// proxydial package for a real protocol handshake addressed to target.
func (f *tcpForwarder) dialNode(ctx context.Context, node model.Proxy, target string) (net.Conn, error) {
	switch node.Scheme {
	case model.SchemeSS, model.SchemeVMess, model.SchemeTrojan, model.SchemeSocks4, model.SchemeHysteria2, model.SchemeAnyTLS:
		d, err := proxydial.New(node)
		if err != nil {
			// Unsupported transport (e.g. vmess grpc/h2): refuse rather than
			// raw-TCP fallback — piping client bytes to a protocol-speaking
			// node without a handshake just hangs the client. SOCKS4 is routed
			// here because net/http can't speak socks4://, so the entry layer
			// must perform the real SOCKS4/4a handshake via proxydial.
			return nil, fmt.Errorf("entry: cannot forward via %s: %w", node.Scheme, err)
		}
		return d.Dial(ctx, node, target)
	}

	addr := net.JoinHostPort(node.Host, strconv.Itoa(node.Port))
	upstream, err := f.dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	switch node.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS:
		// Issue CONNECT through the HTTP proxy.
		req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"
		if _, err := upstream.Write([]byte(req)); err != nil {
			_ = upstream.Close()
			return nil, err
		}
		if err := readHTTPConnectReply(upstream); err != nil {
			_ = upstream.Close()
			return nil, err
		}
	case model.SchemeSocks5:
		if err := socks5ClientHandshake(upstream, target); err != nil {
			_ = upstream.Close()
			return nil, err
		}
	}
	return upstream, nil
}

// readHTTPConnectReply reads the CONNECT response status line + headers and
// accepts any 2xx.
func readHTTPConnectReply(r io.Reader) error {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.Contains(line, " 2") {
		return fmt.Errorf("connect failed: %s", strings.TrimSpace(line))
	}
	for {
		hl, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		if hl == "\r\n" || hl == "\n" {
			return nil
		}
	}
}

// socks5ClientHandshake performs the client side of a SOCKS5 no-auth CONNECT to
// target (host:port) over the upstream connection.
func socks5ClientHandshake(upstream net.Conn, target string) error {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("bad port: %s", portStr)
	}
	// Greeting: no-auth.
	if _, err := upstream.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(upstream, resp); err != nil {
		return err
	}
	if resp[0] != 0x05 || resp[1] != 0x00 {
		return errors.New("socks5: greeting rejected")
	}
	// Request.
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 0x01)
			req = append(req, v4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("socks5: host too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	portBytes := []byte{byte(port >> 8), byte(port & 0xff)}
	req = append(req, portBytes...)
	if _, err := upstream.Write(req); err != nil {
		return err
	}
	rep := make([]byte, 4)
	if _, err := io.ReadFull(upstream, rep); err != nil {
		return err
	}
	if rep[1] != 0x00 {
		return fmt.Errorf("socks5: connect rejected 0x%02x", rep[1])
	}
	// Drain the bind address based on the address type.
	var rest int
	switch rep[3] {
	case 0x01:
		rest = 4 + 2
	case 0x04:
		rest = 16 + 2
	case 0x03:
		ln := make([]byte, 1)
		if _, err := io.ReadFull(upstream, ln); err != nil {
			return err
		}
		rest = int(ln[0]) + 2
	default:
		return errors.New("socks5: bad bind atyp")
	}
	buf := make([]byte, rest)
	if _, err := io.ReadFull(upstream, buf); err != nil {
		return err
	}
	return nil
}
