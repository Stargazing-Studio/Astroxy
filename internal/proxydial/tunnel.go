package proxydial

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

const handshakeTimeout = 30 * time.Second

type NetworkDialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

func DialContext(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	return DialWith(ctx, p, target, &net.Dialer{})
}

func DialWith(ctx context.Context, p model.Proxy, target string, network NetworkDialer) (net.Conn, error) {
	if engine, _ := ctx.Value(engineKey{}).(OutboundEngine); engine != nil && !Forwardable(p) && engine.Supports(p) {
		return engine.Dial(ctx, p, target)
	}
	if required, _ := ctx.Value(verifyTLSKey{}).(bool); required {
		p = VerifiedProxy(p)
	}
	if len(p.Relays) > 0 {
		return nil, ErrUnsupported
	}
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5:
	default:
		d, err := New(p)
		if err != nil {
			return nil, err
		}
		return d.Dial(ctx, p, target)
	}
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	conn, err := netguard.Dial(ctx, "tcp", net.JoinHostPort(p.Host, strconv.Itoa(p.Port)), network.DialContext)
	if err != nil {
		return nil, err
	}
	finish := bindHandshake(ctx, conn)
	defer finish()
	var tunnel net.Conn = conn
	if p.Scheme == model.SchemeHTTPS || (p.Scheme == model.SchemeSocks5 && p.Transport != nil && p.Transport.TLS) {
		tlsConfig := &tls.Config{ServerName: p.Host, MinVersion: tls.VersionTLS12}
		if t := p.Transport; t != nil {
			if t.SNI != "" {
				tlsConfig.ServerName = t.SNI
			}
			tlsConfig.InsecureSkipVerify = t.SkipCert
			tlsConfig.NextProtos = t.ALPN
		}
		tlsConn := tls.Client(conn, tlsConfig)
		if err = tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("proxy TLS handshake: %w", err)
		}
		tunnel = tlsConn
	}
	if p.Scheme == model.SchemeSocks5 {
		err = HandshakeSOCKS5(tunnel, target, p.Username, p.Password)
	} else {
		tunnel, err = connectHTTP(tunnel, p, target)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return tunnel, nil
}

func dialTCP(ctx context.Context, address string) (net.Conn, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	conn, err := netguard.Dial(ctx, "tcp", address, (&net.Dialer{}).DialContext)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	finish := bindHandshake(ctx, conn)
	return conn, func() { finish(); cancel() }, nil
}

func bindHandshake(ctx context.Context, conn net.Conn) func() {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	return func() {
		stop()
		_ = conn.SetDeadline(time.Time{})
	}
}

func connectHTTP(conn net.Conn, p model.Proxy, target string) (net.Conn, error) {
	if _, _, err := net.SplitHostPort(target); err != nil {
		return nil, fmt.Errorf("proxy: invalid target: %w", err)
	}
	req := &http.Request{Method: http.MethodConnect, Host: target, Header: make(http.Header)}
	if p.Username != "" || p.Password != "" {
		credentials := base64.StdEncoding.EncodeToString([]byte(p.Username + ":" + p.Password))
		req.Header.Set("Proxy-Authorization", "Basic "+credentials)
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target); err != nil {
		return nil, err
	}
	if err := req.Header.Write(conn); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(conn, "\r\n"); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == 403 || resp.StatusCode == 404 || resp.StatusCode == 429 || resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504 {
			return nil, &TargetRejection{Protocol: "http", Code: resp.StatusCode}
		}
		return nil, fmt.Errorf("proxy CONNECT: %s", resp.Status)
	}
	return &bufferedConn{Conn: conn, reader: reader}, nil
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func HandshakeSOCKS5(conn net.Conn, target, username, password string) error {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	atyp, address, err := socksAddr(host, port)
	if err != nil {
		return err
	}
	methods := []byte{5, 1, 0}
	if username != "" || password != "" {
		methods = []byte{5, 2, 0, 2}
	}
	if _, err := conn.Write(methods); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != 5 {
		return fmt.Errorf("socks5: invalid version %d", reply[0])
	}
	switch reply[1] {
	case 0:
	case 2:
		if len(username) > 255 || len(password) > 255 {
			return fmt.Errorf("socks5: credential too long")
		}
		auth := append([]byte{1, byte(len(username))}, username...)
		auth = append(auth, byte(len(password)))
		auth = append(auth, password...)
		if _, err := conn.Write(auth); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			return err
		}
		if reply[0] != 1 || reply[1] != 0 {
			return fmt.Errorf("socks5: authentication rejected")
		}
	default:
		return fmt.Errorf("socks5: authentication method rejected: %d", reply[1])
	}
	request := append([]byte{5, 1, 0, atyp}, address...)
	if _, err := conn.Write(request); err != nil {
		return err
	}
	var response [4]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		return err
	}
	if response[0] == 5 && response[1] >= 2 && response[1] <= 6 {
		return &TargetRejection{Protocol: "socks5", Code: int(response[1])}
	}
	if response[0] != 5 || response[1] != 0 {
		return fmt.Errorf("socks5: connect rejected: %d", response[1])
	}
	var remaining int64
	switch response[3] {
	case 1:
		remaining = 6
	case 4:
		remaining = 18
	case 3:
		var length [1]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil {
			return err
		}
		remaining = int64(length[0]) + 2
	default:
		return fmt.Errorf("socks5: invalid address type %d", response[3])
	}
	_, err = io.CopyN(io.Discard, conn, remaining)
	return err
}
