package proxydial

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// selfSignedCert generates a throwaway self-signed TLS certificate for the
// loopback test server. anyTLS servers use self-signed certs in practice, so
// the client must set InsecureSkipVerify (the test Proxy does).
func selfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "anytls-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// anytlsTestServer is a minimal anyTLS server for the loopback test. It does
// the real server-side wire format: TLS 1.3 (ALPN anytls), auth opener
// sha256(password)[32] + padding0, then reads session frames (cmd/sid/len/data),
// answers cmdSettings with cmdServerSettings, sends cmdSYNACK on the first
// cmdSYN, reads the SocksAddr target from the first cmdPSH on that stream, dials
// it, and relays data via cmdPSH. This mirrors the reference server enough to
// exercise the client handshake and bidirectional data path.
func anytlsTestServer(t *testing.T, ln net.Listener, password string, cert tls.Certificate, expectAuthFail bool, dial func(network, addr string) (net.Conn, error)) {
	t.Helper()
	c, err := ln.Accept()
	if err != nil {
		return
	}
	defer c.Close()
	tlsConn := tls.Server(c, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"anytls"},
		Certificates: []tls.Certificate{cert},
	})
	if err := tlsConn.Handshake(); err != nil {
		t.Errorf("server tls handshake: %v", err)
		return
	}
	// Auth opener: sha256(password)[32] + uint16 paddingLen + padding.
	auth := make([]byte, 32)
	if _, err := io.ReadFull(tlsConn, auth); err != nil {
		t.Errorf("server read auth hash: %v", err)
		return
	}
	want := sha256.Sum256([]byte(password))
	if !equalBytes(auth, want[:]) {
		// Auth mismatch: a real anyTLS server drops the connection here. Tests
		// that expect this path pass expectAuthFail=true so we close silently
		// rather than failing the test; otherwise it's a server-side error.
		if !expectAuthFail {
			t.Errorf("server: auth hash mismatch")
		}
		return
	}
	var padLen [2]byte
	if _, err := io.ReadFull(tlsConn, padLen[:]); err != nil {
		t.Errorf("server read pad len: %v", err)
		return
	}
	pl := binary.BigEndian.Uint16(padLen[:])
	if pl > 0 {
		tmp := make([]byte, pl)
		if _, err := io.ReadFull(tlsConn, tmp); err != nil {
			t.Errorf("server read padding: %v", err)
			return
		}
	}

	type stream struct {
		target string
		up     net.Conn
	}
	streams := map[uint32]*stream{}
	defer func() {
		for _, s := range streams {
			if s.up != nil {
				s.up.Close()
			}
		}
	}()

	var hdr [7]byte
	for {
		if _, err := io.ReadFull(tlsConn, hdr[:]); err != nil {
			return
		}
		cmd := hdr[0]
		sid := binary.BigEndian.Uint32(hdr[1:5])
		length := binary.BigEndian.Uint16(hdr[5:7])
		data := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(tlsConn, data); err != nil {
				return
			}
		}
		switch cmd {
		case anytlsCmdSettings:
			// Reply with server settings v=2.
			_ = writeAnytlsFrame(tlsConn, anytlsCmdServerSettings, 0, []byte("v=2"))
		case anytlsCmdSYN:
			streams[sid] = &stream{}
			// Confirm the stream is open (no data = success).
			_ = writeAnytlsFrame(tlsConn, anytlsCmdSYNACK, sid, nil)
		case anytlsCmdPSH:
			s, ok := streams[sid]
			if !ok {
				_ = writeAnytlsFrame(tlsConn, anytlsCmdAlert, 0, []byte("no such stream"))
				return
			}
			if s.target == "" {
				// First PSH carries the SocksAddr target.
				tgt, err := parseSocksAddr(data)
				if err != nil {
					_ = writeAnytlsFrame(tlsConn, anytlsCmdSYNACK, sid, []byte(err.Error()))
					return
				}
				s.target = tgt
				up, err := dial("tcp", tgt)
				if err != nil {
					_ = writeAnytlsFrame(tlsConn, anytlsCmdSYNACK, sid, []byte(err.Error()))
					return
				}
				s.up = up
				// Relay upstream -> client (cmdPSH) in a goroutine.
				go relayUpToClient(tlsConn, up, sid)
			} else if s.up != nil {
				if _, err := s.up.Write(data); err != nil {
					return
				}
			}
		case anytlsCmdFIN:
			if s, ok := streams[sid]; ok {
				if s.up != nil {
					s.up.Close()
				}
				delete(streams, sid)
			}
			return
		case anytlsCmdHeartRequest:
			_ = writeAnytlsFrame(tlsConn, anytlsCmdHeartResponse, sid, nil)
		}
	}
}

func relayUpToClient(tlsConn net.Conn, up net.Conn, sid uint32) {
	buf := make([]byte, 32*1024)
	for {
		n, err := up.Read(buf)
		if n > 0 {
			if werr := writeAnytlsFrame(tlsConn, anytlsCmdPSH, sid, buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			_ = writeAnytlsFrame(tlsConn, anytlsCmdFIN, sid, nil)
			return
		}
	}
}

func writeAnytlsFrame(w io.Writer, cmd byte, sid uint32, data []byte) error {
	hdr := [7]byte{cmd, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(hdr[1:5], sid)
	binary.BigEndian.PutUint16(hdr[5:7], uint16(len(data)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}

// parseSocksAddr decodes an atyp+addr+port SOCKS address (the payload of the
// first cmdPSH on a stream) into a host:port string.
func parseSocksAddr(b []byte) (string, error) {
	if len(b) < 1 {
		return "", errors.New("empty socksaddr")
	}
	atyp := b[0]
	b = b[1:]
	var host string
	switch atyp {
	case 0x01:
		if len(b) < 6 {
			return "", errors.New("short ipv4")
		}
		host = net.IP(b[:4]).String()
		b = b[4:]
	case 0x03:
		if len(b) < 1 {
			return "", errors.New("short domain len")
		}
		n := int(b[0])
		if len(b) < 1+n+2 {
			return "", errors.New("short domain")
		}
		host = string(b[1 : 1+n])
		b = b[1+n:]
	case 0x04:
		if len(b) < 18 {
			return "", errors.New("short ipv6")
		}
		host = net.IP(b[:16]).String()
		b = b[16:]
	default:
		return "", errors.New("bad atyp")
	}
	if len(b) < 2 {
		return "", errors.New("short port")
	}
	port := binary.BigEndian.Uint16(b[:2])
	return net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestAnyTLSHandshakeAndRelay runs the full anyTLS client handshake against a
// loopback anyTLS server and verifies bidirectional data flow through the
// tunnel: the client reaches a local echo target via the node and gets its
// bytes back. This proves the in-package client speaks the protocol correctly.
func TestAnyTLSHandshakeAndRelay(t *testing.T) {
	// Local echo "target" the anyTLS server will dial on the client's behalf.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { _, _ = io.Copy(c, c); c.Close() }(c)
		}
	}()

	// anyTLS node listener (TLS terminates on the server goroutine).
	nodeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer nodeLn.Close()
	password := "s3cret-pw"
	cert := selfSignedCert(t)
	srvErr := make(chan error, 1)
	go func() {
		anytlsTestServer(t, nodeLn, password, cert, false, net.Dial)
		srvErr <- nil
	}()

	p := model.Proxy{
		Scheme:    model.SchemeAnyTLS,
		Host:      nodeLn.Addr().(*net.TCPAddr).IP.String(),
		Port:      nodeLn.Addr().(*net.TCPAddr).Port,
		Password:  password,
		Transport: &model.Transport{SkipCert: true}, // self-signed test cert
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, echoLn.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	payload := "anytls-loopback-hello"
	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf) != payload {
		t.Fatalf("echo = %q, want %q", buf, payload)
	}
}

// TestAnyTLSAuthRejected verifies a wrong password is surfaced as an error
// (the server drops the connection on auth mismatch) rather than a false-alive.
func TestAnyTLSAuthRejected(t *testing.T) {
	nodeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer nodeLn.Close()
	go anytlsTestServer(t, nodeLn, "correct-password", selfSignedCert(t), true, net.Dial)

	p := model.Proxy{
		Scheme:    model.SchemeAnyTLS,
		Host:      nodeLn.Addr().(*net.TCPAddr).IP.String(),
		Port:      nodeLn.Addr().(*net.TCPAddr).Port,
		Password:  "wrong-password",
		Transport: &model.Transport{SkipCert: true},
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = d.Dial(ctx, p, "example.com:80")
	if err == nil {
		t.Fatal("expected error for wrong password")
	}
	// The server closes on auth mismatch; the client surfaces a read/EOF error.
	if !strings.Contains(err.Error(), "anytls") {
		t.Fatalf("error should be anytls-prefixed: %v", err)
	}
}
