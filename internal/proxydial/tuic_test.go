package proxydial

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/quicvarint"
)

// wantTuicUUID is the 16-byte big-endian layout of
// "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12" (same value as vless_test.go).
var wantTuicUUID = []byte{
	0xb8, 0x31, 0xf8, 0xa4, 0x3a, 0x28, 0x4e, 0x87,
	0xbf, 0x4d, 0x7a, 0x3f, 0x8c, 0x1e, 0x9d, 0x12,
}

// tuicSelfSignedCert generates a throwaway self-signed TLS 1.3 certificate for
// the loopback QUIC test server. TUIC servers commonly use self-signed certs,
// so the client sets InsecureSkipVerify (the test Proxy does too).
func tuicSelfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "tuic-test"},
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

// readTuicFrameType reads a single QUIC varint (the TUIC frame TYPE) from r.
func readTuicFrameType(r io.Reader) (uint64, error) {
	br := quicvarint.NewReader(r)
	return quicvarint.Read(br)
}

// readVarintBytes reads a varint length prefix then that many bytes.
func readVarintBytes(r io.Reader) ([]byte, error) {
	br := quicvarint.NewReader(r)
	n, err := quicvarint.Read(br)
	if err != nil {
		return nil, err
	}
	out := make([]byte, n)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

// TestTuicAuthenticateFrame verifies the Authenticate frame carries TYPE=4, an
// empty token, the uuid (length-prefixed), and the password (length-prefixed).
func TestTuicAuthenticateFrame(t *testing.T) {
	uuid := wantTuicUUID
	password := "s3cret-pw"
	frame := buildTuicAuthenticate(uuid, []byte(password))

	r := bytesReader(frame)

	typ, err := readTuicFrameType(r)
	if err != nil {
		t.Fatalf("read type: %v", err)
	}
	if typ != tuicTypeAuthenticate {
		t.Fatalf("type = %d, want %d (Authenticate)", typ, tuicTypeAuthenticate)
	}

	// token_len = 0 (no token).
	tok, err := readVarintBytes(r)
	if err != nil {
		t.Fatalf("read token: %v", err)
	}
	if len(tok) != 0 {
		t.Errorf("token = %v, want empty", tok)
	}

	// uuid (length-prefixed 16 bytes).
	uuidBytes, err := readVarintBytes(r)
	if err != nil {
		t.Fatalf("read uuid: %v", err)
	}
	if len(uuidBytes) != 16 {
		t.Fatalf("uuid len = %d, want 16", len(uuidBytes))
	}
	for i, want := range uuid {
		if uuidBytes[i] != want {
			t.Errorf("uuid byte[%d] = %#x, want %#x", i, uuidBytes[i], want)
		}
	}

	// password (length-prefixed).
	pwBytes, err := readVarintBytes(r)
	if err != nil {
		t.Fatalf("read password: %v", err)
	}
	if string(pwBytes) != password {
		t.Errorf("password = %q, want %q", pwBytes, password)
	}

	// No trailing bytes.
	rest := make([]byte, 1)
	if n, err := r.Read(rest); n != 0 || err == nil {
		t.Errorf("expected EOF, got %d bytes / err=%v", n, err)
	}
}

// TestTuicConnectFrameDomain verifies the Connect frame is TYPE=1 + atyp(0x03
// domain) + addr + port. The address body is produced by socksAddr, so this
// re-checks the framing the dialer sends on the tunnel stream.
func TestTuicConnectFrameDomain(t *testing.T) {
	atyp, addrBuf, err := socksAddr("example.com", "443")
	if err != nil {
		t.Fatal(err)
	}
	if atyp != 0x03 {
		t.Fatalf("atyp = %#x, want 0x03 (domain)", atyp)
	}
	frame := buildTuicConnect(atyp, addrBuf)

	r := bytesReader(frame)

	typ, err := readTuicFrameType(r)
	if err != nil {
		t.Fatalf("read type: %v", err)
	}
	if typ != tuicTypeConnect {
		t.Fatalf("type = %d, want %d (Connect)", typ, tuicTypeConnect)
	}

	atypByte, err := r.ReadByte()
	if err != nil {
		t.Fatalf("read atyp: %v", err)
	}
	if atypByte != 0x03 {
		t.Errorf("atyp = %#x, want 0x03 (domain)", atypByte)
	}

	// domain length + domain.
	domLen, err := r.ReadByte()
	if err != nil {
		t.Fatalf("read domain len: %v", err)
	}
	if domLen != 11 {
		t.Fatalf("domain len = %d, want 11", domLen)
	}
	dom := make([]byte, domLen)
	if _, err := io.ReadFull(r, dom); err != nil {
		t.Fatalf("read domain: %v", err)
	}
	if string(dom) != "example.com" {
		t.Errorf("domain = %q, want example.com", dom)
	}

	// port (2 bytes BE) = 443 = 0x01 0xbb.
	var port [2]byte
	if _, err := io.ReadFull(r, port[:]); err != nil {
		t.Fatalf("read port: %v", err)
	}
	if port[0] != 0x01 || port[1] != 0xbb {
		t.Errorf("port = %02x %02x, want 01 bb", port[0], port[1])
	}
}

// TestTuicConnectFrameIPv4 verifies the Connect frame with an IPv4 target
// produces atyp 0x01 and the 4+2 byte body.
func TestTuicConnectFrameIPv4(t *testing.T) {
	atyp, addrBuf, err := socksAddr("1.2.3.4", "80")
	if err != nil {
		t.Fatal(err)
	}
	if atyp != 0x01 {
		t.Fatalf("atyp = %#x, want 0x01 (ipv4)", atyp)
	}
	frame := buildTuicConnect(atyp, addrBuf)

	r := bytesReader(frame)

	typ, err := readTuicFrameType(r)
	if err != nil {
		t.Fatalf("read type: %v", err)
	}
	if typ != tuicTypeConnect {
		t.Fatalf("type = %d, want %d (Connect)", typ, tuicTypeConnect)
	}

	atypByte, err := r.ReadByte()
	if err != nil {
		t.Fatalf("read atyp: %v", err)
	}
	if atypByte != 0x01 {
		t.Errorf("atyp = %#x, want 0x01 (ipv4)", atypByte)
	}

	ip := make([]byte, 4)
	if _, err := io.ReadFull(r, ip); err != nil {
		t.Fatalf("read ip: %v", err)
	}
	wantIP := []byte{1, 2, 3, 4}
	for i, b := range wantIP {
		if ip[i] != b {
			t.Errorf("ip byte[%d] = %d, want %d", i, ip[i], b)
		}
	}

	var port [2]byte
	if _, err := io.ReadFull(r, port[:]); err != nil {
		t.Fatalf("read port: %v", err)
	}
	if port[0] != 0x00 || port[1] != 0x50 {
		t.Errorf("port = %02x %02x, want 00 50", port[0], port[1])
	}
}

// TestTuicHandshakeAndRelay runs the full TUIC v5 client handshake against a
// loopback QUIC server and verifies bidirectional data flow: the client reaches
// a local echo target via the node and gets its bytes back. This proves the
// in-package client speaks TUIC v5 (QUIC + TLS 1.3 + Authenticate + Connect)
// correctly enough to relay traffic.
func TestTuicHandshakeAndRelay(t *testing.T) {
	// Local echo "target" the TUIC server will dial on the client's behalf.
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

	// TUIC node UDP listener (QUIC terminates on the server goroutine).
	pktLn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pktLn.Close()
	udpAddr := pktLn.LocalAddr().(*net.UDPAddr)

	cert := tuicSelfSignedCert(t)
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"tuic"},
	}
	quicCfg := &quic.Config{
		MaxIdleTimeout:             30 * time.Second,
		KeepAlivePeriod:            10 * time.Second,
		InitialStreamReceiveWindow: 8 * 1024 * 1024,
		MaxStreamReceiveWindow:     8 * 1024 * 1024,
		DisablePathMTUDiscovery:    true,
	}
	tr := &quic.Transport{Conn: pktLn}
	ln, err := tr.Listen(tlsCfg, quicCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	uuidHex := "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12"
	password := "s3cret-pw"
	srvErr := make(chan error, 1)
	go func() {
		srvErr <- tuicTestServer(t, ln, uuidHex, password, net.Dial)
	}()

	p := model.Proxy{
		Scheme:   model.SchemeTUIC,
		Host:     udpAddr.IP.String(),
		Port:     udpAddr.Port,
		Password: uuidHex,  // tuic uuid folded into Password by the parsers
		Username: password, // tuic password folded into Username
		Transport: &model.Transport{
			SkipCert: true, // self-signed test cert
		},
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, echoLn.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	payload := "tuic-loopback-hello"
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

// TestTuicAuthRejected verifies a wrong uuid/password is surfaced as an error
// rather than a false-alive: the test server, on auth mismatch, closes the
// connection, so the client's Connect stream read/write fails.
func TestTuicAuthRejected(t *testing.T) {
	pktLn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pktLn.Close()
	udpAddr := pktLn.LocalAddr().(*net.UDPAddr)

	cert := tuicSelfSignedCert(t)
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"tuic"},
	}
	quicCfg := &quic.Config{
		MaxIdleTimeout:             30 * time.Second,
		KeepAlivePeriod:            10 * time.Second,
		InitialStreamReceiveWindow: 8 * 1024 * 1024,
		MaxStreamReceiveWindow:     8 * 1024 * 1024,
		DisablePathMTUDiscovery:    true,
	}
	tr := &quic.Transport{Conn: pktLn}
	ln, err := tr.Listen(tlsCfg, quicCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go tuicTestServer(t, ln, "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", "correct-password", net.Dial)

	p := model.Proxy{
		Scheme:   model.SchemeTUIC,
		Host:     udpAddr.IP.String(),
		Port:     udpAddr.Port,
		Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12",
		Username: "wrong-password",
		Transport: &model.Transport{
			SkipCert: true,
		},
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "example.com:80")
	// The server closes on auth mismatch; either Dial fails (stream write
	// error) or the first Write/Read through the tunnel fails. Either way the
	// node must not be falsely alive.
	if err == nil {
		// If Dial succeeded, the tunnel should fail on the first I/O because
		// the server tore the connection down.
		_, werr := conn.Write([]byte("ping"))
		_, rerr := conn.Read(make([]byte, 16))
		if werr == nil && rerr == nil {
			conn.Close()
			t.Fatal("expected error for wrong password, got a working tunnel")
		}
		conn.Close()
	}
}

// tuicTestServer is a minimal TUIC v5 server for the loopback test. It does the
// real server-side wire format: QUIC + TLS 1.3 (ALPN tuic), accepts the first
// bidirectional stream and reads the Authenticate frame (verifying uuid +
// password), accepts a second bidirectional stream, reads the Connect frame,
// dials the target, and relays bytes through it.
//
// expectUUID is the canonical dashed uuid string the client must present; the
// server parses it to 16 raw bytes and compares against the frame's uuid bytes.
// On mismatch the server returns early (closing the QUIC connection via the
// deferred CloseWithError), mirroring a real TUIC server so the client's
// subsequent I/O fails rather than producing a false-alive verdict.
func tuicTestServer(t *testing.T, ln *quic.Listener, expectUUID, expectPassword string, dial func(network, addr string) (net.Conn, error)) error {
	wantUUIDBytes, err := parseVLESSUUID(expectUUID)
	if err != nil {
		return fmt.Errorf("server: bad expectUUID %q: %w", expectUUID, err)
	}
	qconn, err := ln.Accept(context.Background())
	if err != nil {
		return err
	}
	defer qconn.CloseWithError(0, "")

	// First stream: Authenticate.
	authStream, err := qconn.AcceptStream(context.Background())
	if err != nil {
		return fmt.Errorf("accept auth stream: %w", err)
	}
	authPayload, err := readTuicFrame(authStream)
	if err != nil {
		return fmt.Errorf("read auth frame: %w", err)
	}
	_ = authStream.Close()
	gotUUID, gotPassword, perr := parseTuicAuthenticate(authPayload)
	if perr != nil {
		return fmt.Errorf("parse auth: %w", perr)
	}
	if !equalBytes(gotUUID, wantUUIDBytes) || string(gotPassword) != expectPassword {
		// Auth mismatch: a real TUIC server closes the connection. Mirror that
		// so the client's subsequent I/O fails (no false-alive).
		return errors.New("auth mismatch")
	}

	// Second stream: Connect (becomes the tunnel).
	connStream, err := qconn.AcceptStream(context.Background())
	if err != nil {
		return fmt.Errorf("accept connect stream: %w", err)
	}
	connectPayload, err := readTuicFrame(connStream)
	if err != nil {
		return fmt.Errorf("read connect frame: %w", err)
	}
	target, err := parseTuicConnect(connectPayload)
	if err != nil {
		return fmt.Errorf("parse connect: %w", err)
	}
	up, err := dial("tcp", target)
	if err != nil {
		_ = connStream.Close()
		return fmt.Errorf("dial target: %w", err)
	}
	// Relay both directions until either side closes.
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, connStream); done <- struct{}{} }()
	go func() { _, _ = io.Copy(connStream, up); done <- struct{}{} }()
	<-done
	_ = up.Close()
	_ = connStream.Close()
	return nil
}

// readTuicFrame reads one full TUIC frame from a QUIC stream: the TYPE varint
// followed by the TYPE-specific payload. It returns the payload (without the
// TYPE prefix). The Authenticate and Connect frames have fully-deterministic
// layouts, so we read exactly the bytes each payload needs rather than guessing
// at frame boundaries from short reads.
func readTuicFrame(s *quic.Stream) ([]byte, error) {
	// Read the TYPE varint first (it tells us what payload to expect).
	br := quicvarint.NewReader(s)
	typ, err := quicvarint.Read(br)
	if err != nil {
		return nil, err
	}
	switch typ {
	case tuicTypeAuthenticate:
		// token_len + token + uuid_len + uuid + password_len + password.
		if _, err := readVarintBytes(br); err != nil { // token (ignored)
			return nil, err
		}
		uuid, err := readVarintBytes(br)
		if err != nil {
			return nil, err
		}
		pw, err := readVarintBytes(br)
		if err != nil {
			return nil, err
		}
		// Re-encode the payload (without TYPE) so parseTuicAuthenticate can
		// decode it identically to a freshly-built frame.
		return encodeAuthenticatePayload(uuid, pw), nil
	case tuicTypeConnect:
		// atyp(1) + addr + port(2). Read atyp, then the addr per atyp, then port.
		return readConnectPayload(s)
	default:
		return nil, fmt.Errorf("unexpected tuic frame type %d", typ)
	}
}

// readConnectPayload reads the Connect frame payload (atyp+addr+port) directly
// from the stream using its deterministic layout, so a split QUIC delivery
// cannot yield a partial frame.
func readConnectPayload(s *quic.Stream) ([]byte, error) {
	br := quicvarint.NewReader(s)
	atyp, err := br.ReadByte()
	if err != nil {
		return nil, err
	}
	buf := []byte{atyp}
	switch atyp {
	case 0x01: // IPv4: 4 bytes + 2 port
		tmp := make([]byte, 6)
		if _, err := io.ReadFull(br, tmp); err != nil {
			return nil, err
		}
		buf = append(buf, tmp...)
	case 0x03: // domain: 1 len + n + 2 port
		dlen, err := br.ReadByte()
		if err != nil {
			return nil, err
		}
		buf = append(buf, dlen)
		tmp := make([]byte, int(dlen)+2)
		if _, err := io.ReadFull(br, tmp); err != nil {
			return nil, err
		}
		buf = append(buf, tmp...)
	case 0x04: // IPv6: 16 bytes + 2 port
		tmp := make([]byte, 18)
		if _, err := io.ReadFull(br, tmp); err != nil {
			return nil, err
		}
		buf = append(buf, tmp...)
	default:
		return nil, fmt.Errorf("bad atyp %#x", atyp)
	}
	return buf, nil
}

// encodeAuthenticatePayload re-encodes the Authenticate payload (without the
// TYPE prefix) from its parsed fields, mirroring buildTuicAuthenticate minus
// the TYPE byte. Used by the test server to reconstruct the payload.
func encodeAuthenticatePayload(uuid, password []byte) []byte {
	buf := make([]byte, 0, 16+len(uuid)+len(password)+12)
	buf = quicvarint.Append(buf, 0) // token_len = 0
	buf = quicvarint.Append(buf, uint64(len(uuid)))
	buf = append(buf, uuid...)
	buf = quicvarint.Append(buf, uint64(len(password)))
	buf = append(buf, password...)
	return buf
}

// parseTuicAuthenticate decodes the Authenticate frame payload (everything after
// the TYPE varint) into uuid + password bytes.
func parseTuicAuthenticate(b []byte) (uuid, password []byte, err error) {
	r := bytesReader(b)
	// token (length-prefixed, ignored).
	if _, err := readVarintBytes(r); err != nil {
		return nil, nil, fmt.Errorf("token: %w", err)
	}
	uuid, err = readVarintBytes(r)
	if err != nil {
		return nil, nil, fmt.Errorf("uuid: %w", err)
	}
	password, err = readVarintBytes(r)
	if err != nil {
		return nil, nil, fmt.Errorf("password: %w", err)
	}
	return uuid, password, nil
}

// parseTuicConnect decodes the Connect frame payload (everything after the TYPE
// varint) into a host:port target string, reusing the anytls test's socks-addr
// parser.
func parseTuicConnect(b []byte) (string, error) {
	return parseSocksAddr(b)
}

// bytesReader wraps a []byte as a quicvarint.Reader (io.ByteReader + io.Reader).
type sliceReader struct {
	b   []byte
	off int
}

func bytesReader(b []byte) *sliceReader { return &sliceReader{b: b} }

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.off >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.off:])
	r.off += n
	return n, nil
}

func (r *sliceReader) ReadByte() (byte, error) {
	if r.off >= len(r.b) {
		return 0, io.EOF
	}
	b := r.b[r.off]
	r.off++
	return b, nil
}
