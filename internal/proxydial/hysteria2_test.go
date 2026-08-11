package proxydial

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/qpack"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/quicvarint"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestHysteria2Varint verifies the QUIC varint round-trip for the 1/2/4/8-byte
// encoding boundaries using quicvarint.Append + quicvarint.Read.
func TestHysteria2Varint(t *testing.T) {
	cases := []uint64{
		0,                   // 1-byte min
		63,                  // 1-byte max
		64,                  // 2-byte min
		16383,               // 2-byte max
		16384,               // 4-byte min
		1073741823,          // 4-byte max
		1073741824,          // 8-byte min
		4611686018427387903, // 8-byte max (quicvarint.Max)
		hy2TCPRequestCmd,    // 0x401 — the TCP request command used by hy2
		uint64(hy2PadMin),   // typical padding lengths
		uint64(hy2PadMax),
	}
	for _, want := range cases {
		buf := quicvarint.Append(nil, want)
		// Verify the encoded length matches the spec's 1/2/4/8 step function.
		switch {
		case want <= 63:
			require.Len(t, buf, 1, "value %d", want)
		case want <= 16383:
			require.Len(t, buf, 2, "value %d", want)
		case want <= 1073741823:
			require.Len(t, buf, 4, "value %d", want)
		default:
			require.Len(t, buf, 8, "value %d", want)
		}
		got, n, err := quicvarint.Parse(buf)
		require.NoError(t, err, "parse value %d", want)
		require.Equal(t, want, got, "round-trip value")
		require.Equal(t, len(buf), n, "consumed bytes for value %d", want)
	}
}

// TestHysteria2VarintReaderRoundTrip verifies a varint written through Append
// and read back through a quicvarint.Reader (the path hy2ReadTCPResponse uses)
// matches.
func TestHysteria2VarintReaderRoundTrip(t *testing.T) {
	cases := []uint64{0, 1, 63, 64, 16383, 16384, 0x401, 100000}
	var buf []byte
	for _, v := range cases {
		buf = quicvarint.Append(buf, v)
	}
	r := quicvarint.NewReader(bytes.NewReader(buf))
	for _, want := range cases {
		got, err := quicvarint.Read(r)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

// TestHysteria2TCPRequestFrame verifies the TCP request frame structure:
// varint(0x401) + varint(addrLen) + SOCKS addr + varint(padLen) + padding.
func TestHysteria2TCPRequestFrame(t *testing.T) {
	frame, err := hy2TCPRequestFrame("example.com", "443")
	require.NoError(t, err)
	require.NotEmpty(t, frame)

	r := quicvarint.NewReader(bytes.NewReader(frame))
	// Command must be 0x401.
	cmd, err := quicvarint.Read(r)
	require.NoError(t, err)
	require.Equal(t, uint64(hy2TCPRequestCmd), cmd, "tcp request command")

	// Address length + address.
	addrLen, err := quicvarint.Read(r)
	require.NoError(t, err)
	require.Greater(t, addrLen, uint64(0), "address length")
	addr := make([]byte, addrLen)
	_, err = io.ReadFull(r, addr)
	require.NoError(t, err)
	// SOCKS atyp 0x03 (domain) + len(11) + "example.com" + port 0x01 0xbb.
	require.Equal(t, byte(0x03), addr[0], "atyp domain")
	require.Equal(t, byte(11), addr[1], "domain length")
	require.Equal(t, "example.com", string(addr[2:13]), "domain bytes")
	require.Equal(t, []byte{0x01, 0xbb}, addr[13:15], "port 443 big-endian")

	// Padding length + padding (alphanumeric, 64-512 bytes).
	padLen, err := quicvarint.Read(r)
	require.NoError(t, err)
	require.GreaterOrEqual(t, padLen, uint64(hy2PadMin), "padding >= min")
	require.LessOrEqual(t, padLen, uint64(hy2PadMax), "padding <= max")
	pad := make([]byte, padLen)
	_, err = io.ReadFull(r, pad)
	require.NoError(t, err)
	for i, b := range pad {
		require.Contains(t, string(hy2PadAlphabet), string(b), "padding byte %d not alphanumeric", i)
	}

	// The frame must be fully consumed.
	rest := make([]byte, 1)
	n, err := r.Read(rest)
	require.Equal(t, io.EOF, err, "expected EOF, got %d bytes / %v", n, err)
}

// TestHysteria2TCPRequestFrameIPv4 verifies IPv4 targets use atyp 0x01.
func TestHysteria2TCPRequestFrameIPv4(t *testing.T) {
	frame, err := hy2TCPRequestFrame("1.2.3.4", "80")
	require.NoError(t, err)
	r := quicvarint.NewReader(bytes.NewReader(frame))
	_, _ = quicvarint.Read(r) // cmd
	addrLen, _ := quicvarint.Read(r)
	addr := make([]byte, addrLen)
	_, _ = io.ReadFull(r, addr)
	require.Equal(t, byte(0x01), addr[0], "atyp ipv4")
	require.Equal(t, []byte{1, 2, 3, 4, 0, 80}, addr[1:7], "ipv4 + port 80")
}

// TestHysteria2ReadTCPResponseOK verifies a well-formed success response is
// parsed without error and its padding is consumed.
func TestHysteria2ReadTCPResponseOK(t *testing.T) {
	msg := []byte("")
	pad := []byte("pad-pad-pad") // non-zero padding
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK)) // status 0
	buf = quicvarint.Append(buf, uint64(len(msg)))
	buf = append(buf, msg...)
	buf = quicvarint.Append(buf, uint64(len(pad)))
	buf = append(buf, pad...)
	require.NoError(t, hy2ReadTCPResponse(bytes.NewReader(buf)))
}

// TestHysteria2ReadTCPResponseErr verifies an error status surfaces the server
// message rather than silently succeeding.
func TestHysteria2ReadTCPResponseErr(t *testing.T) {
	msg := []byte("target unreachable")
	pad := []byte("x")
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusErr)) // status 1
	buf = quicvarint.Append(buf, uint64(len(msg)))
	buf = append(buf, msg...)
	buf = quicvarint.Append(buf, uint64(len(pad)))
	buf = append(buf, pad...)
	err := hy2ReadTCPResponse(bytes.NewReader(buf))
	require.Error(t, err)
	require.Contains(t, err.Error(), "target unreachable")
}

// TestHysteria2FrameRoundTripOverQUIC writes a TCP request frame over a real
// QUIC stream and reads it back on the peer side, then writes a TCP response
// frame the other way. This proves the hy2 frame helpers work against real
// quic-go streams (quicvarint.Reader over a quic.Stream), not just bytes.Buffer.
func TestHysteria2FrameRoundTripOverQUIC(t *testing.T) {
	ln := hy2TestListener(t)
	defer ln.Close()

	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept(context.Background())
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.CloseWithError(0, "")
		stream, err := conn.AcceptStream(context.Background())
		if err != nil {
			serverErr <- err
			return
		}
		defer stream.Close()
		// Read the client's TCP request frame.
		if err := hy2ReadTCPRequestForTest(stream); err != nil {
			serverErr <- err
			return
		}
		// Send back a TCP success response frame.
		if _, err := stream.Write(hy2TCPResponseFrameOK()); err != nil {
			serverErr <- err
			return
		}
		// Echo: tunnel mode.
		_, _ = io.Copy(stream, stream)
		serverErr <- nil
	}()

	// Client side: dial the QUIC server directly (no HTTP/3 auth here — this
	// test exercises the TCP frame path over a real QUIC stream only).
	pktConn, err := net.ListenPacket("udp", "")
	require.NoError(t, err)
	defer pktConn.Close()
	tr := &quic.Transport{Conn: pktConn}
	defer tr.Close()
	tlsCfg := &tls.Config{
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{hy2ALPN},
	}
	addr := ln.Addr().(*net.UDPAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	qconn, err := tr.DialEarly(ctx, addr, tlsCfg, &quic.Config{
		EnableDatagrams: true,
		KeepAlivePeriod: hy2KeepAlive,
		MaxIdleTimeout:  hy2IdleTimeout,
	})
	require.NoError(t, err)
	defer qconn.CloseWithError(0, "")

	stream, err := qconn.OpenStreamSync(ctx)
	require.NoError(t, err)
	defer stream.Close()

	// Write the TCP request frame (the same builder Dial uses).
	frame, err := hy2TCPRequestFrame("example.com", "443")
	require.NoError(t, err)
	_, err = stream.Write(frame)
	require.NoError(t, err)

	// Read the server's TCP response (the same parser Dial uses).
	require.NoError(t, hy2ReadTCPResponse(stream))

	// Bidirectional data: write through the tunnel, read the echo.
	payload := []byte("hy2-quic-echo")
	_, err = stream.Write(payload)
	require.NoError(t, err)
	got := make([]byte, len(payload))
	_, err = io.ReadFull(stream, got)
	require.NoError(t, err)
	require.Equal(t, payload, got)

	// Closing the client stream lets the server's io.Copy(stream, stream) see
	// EOF and finish; otherwise the select below would deadlock waiting for a
	// server that is blocked reading.
	require.NoError(t, stream.Close())

	select {
	case e := <-serverErr:
		require.NoError(t, e)
	case <-time.After(3 * time.Second):
		t.Fatal("server did not finish")
	}
}

// TestHysteria2Handshake runs the full hy2 client Dial — QUIC + HTTP/3 auth +
// TCP CONNECT — against a loopback hy2 server and verifies bidirectional data
// flow through the tunnel to a local echo target.
func TestHysteria2Handshake(t *testing.T) {
	// Local echo "target" the hy2 server dials on the client's behalf.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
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

	ln := hy2TestListener(t)
	defer ln.Close()
	password := "hy2-test-pw"

	go hy2TestServer(t, ln, password, echoLn.Addr().String())

	nodeAddr := ln.Addr().(*net.UDPAddr)
	p := model.Proxy{
		Scheme:    model.SchemeHysteria2,
		Host:      nodeAddr.IP.String(),
		Port:      nodeAddr.Port,
		Password:  password,
		Transport: &model.Transport{SkipCert: true}, // self-signed test cert
	}
	d, err := New(p)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, echoLn.Addr().String())
	require.NoError(t, err)
	defer conn.Close()

	payload := "hy2-loopback-hello"
	_, err = conn.Write([]byte(payload))
	require.NoError(t, err)
	buf := make([]byte, len(payload))
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	require.Equal(t, payload, string(buf))
}

// TestHysteria2HandshakeAuthRejected verifies a wrong password is surfaced as
// an auth error (status != 233) rather than a false-alive tunnel.
func TestHysteria2HandshakeAuthRejected(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer echoLn.Close()

	ln := hy2TestListener(t)
	defer ln.Close()
	go hy2TestServer(t, ln, "correct-password", echoLn.Addr().String())

	nodeAddr := ln.Addr().(*net.UDPAddr)
	p := model.Proxy{
		Scheme:    model.SchemeHysteria2,
		Host:      nodeAddr.IP.String(),
		Port:      nodeAddr.Port,
		Password:  "wrong-password",
		Transport: &model.Transport{SkipCert: true},
	}
	d, err := New(p)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = d.Dial(ctx, p, echoLn.Addr().String())
	require.Error(t, err)
	require.Contains(t, err.Error(), "hysteria2")
	require.Contains(t, err.Error(), "auth")
}

// --- hy2 loopback test server helpers ---

// hy2TestListener starts a QUIC listener on a loopback UDP port with a
// self-signed certificate and ALPN "hysteria". Note: we deliberately do NOT use
// http3.ConfigureTLSConfig here — it forces ALPN to "h3", but hy2 negotiates
// "hysteria" (the HTTP/3 layer rides on top of a QUIC conn that already
// negotiated the hysteria ALPN).
func hy2TestListener(t *testing.T) *quic.Listener {
	t.Helper()
	udpConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	cert := selfSignedCert(t)
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{hy2ALPN},
		Certificates: []tls.Certificate{cert},
	}
	ln, err := quic.Listen(udpConn, tlsCfg, &quic.Config{
		EnableDatagrams: true,
		KeepAlivePeriod: hy2KeepAlive,
		MaxIdleTimeout:  hy2IdleTimeout,
	})
	require.NoError(t, err)
	return ln
}

// hy2TestServer is a minimal hy2 server for the loopback test. It handles:
//  1. The HTTP/3 auth request (POST /auth) on the first stream — parses the
//     QPACK headers, checks Hysteria-Auth, replies with status 233 (or 401).
//  2. The TCP CONNECT stream — reads the TCP request frame, dials the target,
//     replies status 0, then relays data bidirectionally.
//
// This mirrors the real hy2 server wire format closely enough to exercise the
// in-package client end-to-end. The HTTP/3 auth is parsed manually (HEADERS
// frame + QPACK decode) rather than via http3.Server, because the TCP CONNECT
// stream is a raw bidirectional stream that http3.Server would reject.
func hy2TestServer(t *testing.T, ln *quic.Listener, password, echoTarget string) {
	t.Helper()
	for {
		conn, err := ln.Accept(context.Background())
		if err != nil {
			return
		}
		go func(conn *quic.Conn) {
			defer conn.CloseWithError(0, "")
			// Stream 0 (client-initiated, first): HTTP/3 auth.
			authStream, err := conn.AcceptStream(context.Background())
			if err != nil {
				return
			}
			ok, err := hy2ServerHandleAuth(t, authStream, password)
			if err != nil {
				t.Logf("hy2srv: auth handler: %v", err)
				return
			}
			if !ok {
				return // auth failed; client surfaces the non-233 status
			}
			// Second stream: TCP CONNECT.
			tcpStream, err := conn.AcceptStream(context.Background())
			if err != nil {
				return
			}
			hy2ServerHandleTCP(t, tcpStream, echoTarget)
		}(conn)
	}
}

// hy2ServerHandleAuth reads the HTTP/3 auth request, checks Hysteria-Auth, and
// writes an HTTP/3 response with the given status (233 on match, 401 otherwise).
// Returns (true, nil) if auth matched.
func hy2ServerHandleAuth(t *testing.T, stream *quic.Stream, password string) (bool, error) {
	// Parse the HTTP/3 HEADERS frame: varint(type) + varint(len) + qpack block.
	r := quicvarint.NewReader(stream)
	ftype, err := quicvarint.Read(r)
	if err != nil {
		return false, fmt.Errorf("read frame type: %w", err)
	}
	flen, err := quicvarint.Read(r)
	if err != nil {
		return false, fmt.Errorf("read frame len: %w", err)
	}
	body := make([]byte, flen)
	if _, err := io.ReadFull(r, body); err != nil {
		return false, fmt.Errorf("read frame body: %w", err)
	}
	if ftype != 0x1 {
		return false, fmt.Errorf("expected HEADERS frame (0x1), got %#x", ftype)
	}

	// Decode QPACK header block.
	dec := qpack.NewDecoder()
	decodeFn := dec.Decode(body)
	var authValue string
	for {
		hf, err := decodeFn()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, fmt.Errorf("qpack decode: %w", err)
		}
		// HTTP/3 lowercases header names; compare case-insensitively.
		if strings.EqualFold(hf.Name, "Hysteria-Auth") {
			authValue = hf.Value
		}
	}

	matched := authValue == password
	status := "233"
	if !matched {
		status = "401"
	}

	// Build the HTTP/3 response HEADERS frame with :status.
	var qpackBuf bytes.Buffer
	enc := qpack.NewEncoder(&qpackBuf)
	if err := enc.WriteField(qpack.HeaderField{Name: ":status", Value: status}); err != nil {
		return false, err
	}
	if err := enc.Close(); err != nil {
		return false, err
	}
	var resp []byte
	resp = quicvarint.Append(resp, 0x1) // HEADERS frame type
	resp = quicvarint.Append(resp, uint64(qpackBuf.Len()))
	resp = append(resp, qpackBuf.Bytes()...)
	if _, err := stream.Write(resp); err != nil {
		return false, fmt.Errorf("write response: %w", err)
	}
	return matched, nil
}

// hy2ServerHandleTCP reads the TCP request frame, dials the target, writes the
// TCP response (status 0), then relays data bidirectionally.
func hy2ServerHandleTCP(t *testing.T, stream *quic.Stream, echoTarget string) {
	t.Helper()
	defer stream.Close()
	// Read TCP request frame: varint(cmd) + varint(addrLen) + addr + varint(padLen) + pad.
	r := quicvarint.NewReader(stream)
	if _, err := quicvarint.Read(r); err != nil { // cmd
		return
	}
	addrLen, err := quicvarint.Read(r)
	if err != nil {
		return
	}
	addr := make([]byte, addrLen)
	if _, err := io.ReadFull(r, addr); err != nil {
		return
	}
	padLen, err := quicvarint.Read(r)
	if err != nil {
		return
	}
	if padLen > 0 {
		pad := make([]byte, padLen)
		if _, err := io.ReadFull(r, pad); err != nil {
			return
		}
	}
	// addr is atyp + body; parse via the shared parseSocksAddr helper.
	target, perr := parseSocksAddr(addr)
	if perr != nil {
		// Report error on the TCP response.
		msg := []byte(perr.Error())
		var buf []byte
		buf = append(buf, byte(hy2TCPStatusErr))
		buf = quicvarint.Append(buf, uint64(len(msg)))
		buf = append(buf, msg...)
		buf = quicvarint.Append(buf, 0) // no padding
		_, _ = stream.Write(buf)
		return
	}
	// In the handshake test, the target is the echo listener we started.
	target = echoTarget

	up, err := net.Dial("tcp", target)
	if err != nil {
		msg := []byte(err.Error())
		var buf []byte
		buf = append(buf, byte(hy2TCPStatusErr))
		buf = quicvarint.Append(buf, uint64(len(msg)))
		buf = append(buf, msg...)
		buf = quicvarint.Append(buf, 0)
		_, _ = stream.Write(buf)
		return
	}
	defer up.Close()

	// TCP success response: status 0 + empty msg + no padding.
	if _, err := stream.Write(hy2TCPResponseFrameOK()); err != nil {
		return
	}

	// Relay bidirectionally.
	go func() { _, _ = io.Copy(up, stream); up.Close() }()
	_, _ = io.Copy(stream, up)
}

// hy2TCPResponseFrameOK builds a minimal TCP success response frame:
// status(0) + varint(msgLen=0) + varint(padLen=0).
func hy2TCPResponseFrameOK() []byte {
	var buf []byte
	buf = append(buf, byte(hy2TCPStatusOK))
	buf = quicvarint.Append(buf, 0) // msg len
	buf = quicvarint.Append(buf, 0) // pad len
	return buf
}

// hy2ReadTCPRequestForTest reads and discards a TCP request frame on the
// server side (used by the QUIC-frame round-trip test).
func hy2ReadTCPRequestForTest(stream *quic.Stream) error {
	r := quicvarint.NewReader(stream)
	if _, err := quicvarint.Read(r); err != nil { // cmd
		return err
	}
	addrLen, err := quicvarint.Read(r)
	if err != nil {
		return err
	}
	addr := make([]byte, addrLen)
	if _, err := io.ReadFull(r, addr); err != nil {
		return err
	}
	padLen, err := quicvarint.Read(r)
	if err != nil {
		return err
	}
	if padLen > 0 {
		pad := make([]byte, padLen)
		if _, err := io.ReadFull(r, pad); err != nil {
			return err
		}
	}
	return nil
}
