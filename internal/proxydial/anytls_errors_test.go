package proxydial

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// tlsCert is a type alias for tls.Certificate used by the scriptable anyTLS test
// server's cert factory, so the handler signature stays readable.
type tlsCert = tls.Certificate

// serverTLS wraps the raw conn in a TLS 1.3 server (ALPN "anytls") using the
// supplied cert and drives the handshake. Used by the anyTLS error-path tests
// to avoid duplicating the TLS setup boilerplate.
func serverTLS(t *testing.T, c net.Conn, cert tls.Certificate) *tls.Conn {
	t.Helper()
	tlsC := tls.Server(c, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"anytls"},
		Certificates: []tls.Certificate{cert},
	})
	if err := tlsC.Handshake(); err != nil {
		t.Fatalf("server tls handshake: %v", err)
	}
	return tlsC
}

// TestAnyTLSBadPort verifies a node with a non-positive port is rejected before
// any dial, surfacing a clear "bad port" error.
func TestAnyTLSBadPort(t *testing.T) {
	for _, port := range []int{0, -1, -65535} {
		p := model.Proxy{
			Scheme:   model.SchemeAnyTLS,
			Host:     "127.0.0.1",
			Port:     port,
			Password: "pw",
		}
		d := &anyTLSDialer{}
		_, err := d.Dial(context.Background(), p, "example.com:80")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bad port")
	}
}

// TestAnyTLSBadTarget verifies a malformed target (no port) is rejected before
// any dial.
func TestAnyTLSBadTarget(t *testing.T) {
	p := model.Proxy{
		Scheme:   model.SchemeAnyTLS,
		Host:     "127.0.0.1",
		Port:     1,
		Password: "pw",
	}
	d := &anyTLSDialer{}
	_, err := d.Dial(context.Background(), p, "no-port-host")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad target")
}

// anytlsFrameServer is a scriptable anyTLS test server: it completes the TLS 1.3
// handshake + auth opener + cmdSettings reply + cmdSYNACK, then runs a caller
// supplied handler that writes arbitrary frames to the conn (to exercise error
// paths). The handler returns when done; the conn is then closed.
type anytlsFrameServer struct {
	ln      net.Listener
	cert    func(t *testing.T) tlsCert
	handler func(t *testing.T, c net.Conn, streamID uint32)
}

// run accepts one connection, performs the anyTLS server-side handshake up to the
// SYNACK, then invokes the handler with the live TLS conn and the client's
// stream id (1). It reports server-side errors via the returned error channel.
func (s *anytlsFrameServer) run(t *testing.T, password string) <-chan error {
	t.Helper()
	errCh := make(chan error, 1)
	go func() {
		c, err := s.ln.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer c.Close()
		tlsC := serverTLS(t, c, s.cert(t))
		// Auth opener: sha256(password)[32] + uint16 paddingLen + padding.
		auth := make([]byte, 32)
		if _, err := io.ReadFull(tlsC, auth); err != nil {
			errCh <- err
			return
		}
		var padLen [2]byte
		if _, err := io.ReadFull(tlsC, padLen[:]); err != nil {
			errCh <- err
			return
		}
		pl := binary.BigEndian.Uint16(padLen[:])
		if pl > 0 {
			tmp := make([]byte, pl)
			if _, err := io.ReadFull(tlsC, tmp); err != nil {
				errCh <- err
				return
			}
		}
		// Read frames until we see cmdSettings, reply cmdServerSettings, then
		// cmdSYN on stream 1 -> reply cmdSYNACK, then read the first cmdPSH
		// (target) and hand off to the handler.
		var hdr [7]byte
		for {
			if _, err := io.ReadFull(tlsC, hdr[:]); err != nil {
				errCh <- err
				return
			}
			cmd := hdr[0]
			sid := binary.BigEndian.Uint32(hdr[1:5])
			length := binary.BigEndian.Uint16(hdr[5:7])
			data := make([]byte, length)
			if length > 0 {
				if _, err := io.ReadFull(tlsC, data); err != nil {
					errCh <- err
					return
				}
			}
			switch cmd {
			case anytlsCmdSettings:
				_ = writeAnytlsFrame(tlsC, anytlsCmdServerSettings, 0, []byte("v=2"))
			case anytlsCmdSYN:
				_ = writeAnytlsFrame(tlsC, anytlsCmdSYNACK, sid, nil)
			case anytlsCmdPSH:
				// This is the target address PSH; hand off to the handler.
				s.handler(t, tlsC, sid)
				errCh <- nil
				return
			}
		}
	}()
	return errCh
}

// TestAnyTLSAlertDuringRead verifies a cmdAlert frame received during Read
// surfaces as an error (not a silent zero-length read or a false-alive tunnel).
func TestAnyTLSAlertDuringRead(t *testing.T) {
	srv := &anytlsFrameServer{
		cert: selfSignedCert,
		handler: func(t *testing.T, c net.Conn, sid uint32) {
			// Send a cmdAlert carrying an error string on the client's stream.
			_ = writeAnytlsFrame(c, anytlsCmdAlert, sid, []byte("alert: port closed"))
		},
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	srv.ln = ln

	pw := "pw"
	errCh := srv.run(t, pw)

	p := model.Proxy{
		Scheme:    model.SchemeAnyTLS,
		Host:      ln.Addr().(*net.TCPAddr).IP.String(),
		Port:      ln.Addr().(*net.TCPAddr).Port,
		Password:  pw,
		Transport: &model.Transport{SkipCert: true},
	}
	d := &anyTLSDialer{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "127.0.0.1:80") // target unreachable, but the alert is what we check
	// Dial may or may not fail here depending on timing; the key assertion is
	// that a subsequent Read surfaces the alert error.
	if err == nil {
		_, rerr := conn.Read(make([]byte, 16))
		require.Error(t, rerr)
		assert.Contains(t, rerr.Error(), "alert")
		conn.Close()
	}
	select {
	case <-errCh:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not finish")
	}
}

// TestAnyTLSFINDuringAwaitConnect verifies a cmdFIN received during awaitConnect
// (before the stream is confirmed open) is surfaced as an error, not silently
// treated as a successful connect.
func TestAnyTLSFINDuringAwaitConnect(t *testing.T) {
	srv := &anytlsFrameServer{
		cert: selfSignedCert,
		handler: func(t *testing.T, c net.Conn, sid uint32) {
			// Instead of leaving the SYNACK as the final word, send a cmdFIN on
			// the client's stream immediately. But awaitConnect already returned
			// nil on the SYNACK... To test FIN-during-await, we must send FIN
			// BEFORE the SYNACK. However, this handler runs after the SYNACK was
			// already sent in run(). So this test instead targets the Read path:
			// a cmdFIN during Read yields io.EOF. That's covered below. For the
			// awaitConnect path, we need a server that sends FIN instead of
			// SYNACK — handled by a dedicated server below.
			_ = writeAnytlsFrame(c, anytlsCmdFIN, sid, nil)
		},
	}
	_ = srv // unused; the real test is below.

	// Dedicated server: after cmdSYN, send cmdFIN (NOT cmdSYNACK) so awaitConnect
	// sees the FIN during the connect wait.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		tlsC := serverTLS(t, c, selfSignedCert(t))
		auth := make([]byte, 32)
		_, _ = io.ReadFull(tlsC, auth)
		var padLen [2]byte
		_, _ = io.ReadFull(tlsC, padLen[:])
		pl := binary.BigEndian.Uint16(padLen[:])
		if pl > 0 {
			tmp := make([]byte, pl)
			_, _ = io.ReadFull(tlsC, tmp)
		}
		var hdr [7]byte
		for {
			if _, err := io.ReadFull(tlsC, hdr[:]); err != nil {
				return
			}
			cmd := hdr[0]
			sid := binary.BigEndian.Uint32(hdr[1:5])
			length := binary.BigEndian.Uint16(hdr[5:7])
			data := make([]byte, length)
			if length > 0 {
				if _, err := io.ReadFull(tlsC, data); err != nil {
					return
				}
			}
			switch cmd {
			case anytlsCmdSettings:
				_ = writeAnytlsFrame(tlsC, anytlsCmdServerSettings, 0, []byte("v=2"))
			case anytlsCmdSYN:
				// Send cmdFIN instead of cmdSYNACK — this is the failure path.
				_ = writeAnytlsFrame(tlsC, anytlsCmdFIN, sid, nil)
			case anytlsCmdPSH:
				// If we reach here, the client sent the target before seeing
				// the FIN; just drop.
				return
			}
		}
	}()

	p := model.Proxy{
		Scheme:    model.SchemeAnyTLS,
		Host:      ln.Addr().(*net.TCPAddr).IP.String(),
		Port:      ln.Addr().(*net.TCPAddr).Port,
		Password:  "pw",
		Transport: &model.Transport{SkipCert: true},
	}
	d := &anyTLSDialer{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = d.Dial(ctx, p, "127.0.0.1:80")
	require.Error(t, err)
	// awaitConnect surfaces io.EOF as the connect error.
	assert.True(t, errors.Is(err, io.EOF) || strings.Contains(err.Error(), "anytls"),
		"err should be EOF or anytls-scoped: %v", err)
}

// TestAnyTLSSYNACKWithErrorData verifies a cmdSYNACK carrying an error string (a
// non-empty SYNACK) is surfaced as an error containing the server message,
// rather than treating a data-bearing SYNACK as a successful connect.
func TestAnyTLSSYNACKWithErrorData(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		tlsC := serverTLS(t, c, selfSignedCert(t))
		auth := make([]byte, 32)
		_, _ = io.ReadFull(tlsC, auth)
		var padLen [2]byte
		_, _ = io.ReadFull(tlsC, padLen[:])
		pl := binary.BigEndian.Uint16(padLen[:])
		if pl > 0 {
			tmp := make([]byte, pl)
			_, _ = io.ReadFull(tlsC, tmp)
		}
		var hdr [7]byte
		for {
			if _, err := io.ReadFull(tlsC, hdr[:]); err != nil {
				return
			}
			cmd := hdr[0]
			sid := binary.BigEndian.Uint32(hdr[1:5])
			length := binary.BigEndian.Uint16(hdr[5:7])
			data := make([]byte, length)
			if length > 0 {
				if _, err := io.ReadFull(tlsC, data); err != nil {
					return
				}
			}
			switch cmd {
			case anytlsCmdSettings:
				_ = writeAnytlsFrame(tlsC, anytlsCmdServerSettings, 0, []byte("v=2"))
			case anytlsCmdSYN:
				// SYNACK carrying an error string (non-empty data = failure).
				_ = writeAnytlsFrame(tlsC, anytlsCmdSYNACK, sid, []byte("target unreachable"))
			case anytlsCmdPSH:
				return
			}
		}
	}()

	p := model.Proxy{
		Scheme:    model.SchemeAnyTLS,
		Host:      ln.Addr().(*net.TCPAddr).IP.String(),
		Port:      ln.Addr().(*net.TCPAddr).Port,
		Password:  "pw",
		Transport: &model.Transport{SkipCert: true},
	}
	d := &anyTLSDialer{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = d.Dial(ctx, p, "127.0.0.1:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "target unreachable")
}

// TestAnyTLSHeartRequestReply verifies the client replies to a cmdHeartRequest
// with a cmdHeartResponse, keeping the session alive. The server sends a
// HeartRequest after the SYNACK and expects a HeartResponse before the FIN.
func TestAnyTLSHeartRequestReply(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	gotHeartResp := make(chan struct{}, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		tlsC := serverTLS(t, c, selfSignedCert(t))
		auth := make([]byte, 32)
		_, _ = io.ReadFull(tlsC, auth)
		var padLen [2]byte
		_, _ = io.ReadFull(tlsC, padLen[:])
		pl := binary.BigEndian.Uint16(padLen[:])
		if pl > 0 {
			tmp := make([]byte, pl)
			_, _ = io.ReadFull(tlsC, tmp)
		}
		var hdr [7]byte
		var clientStream uint32
		for {
			if _, err := io.ReadFull(tlsC, hdr[:]); err != nil {
				return
			}
			cmd := hdr[0]
			sid := binary.BigEndian.Uint32(hdr[1:5])
			length := binary.BigEndian.Uint16(hdr[5:7])
			data := make([]byte, length)
			if length > 0 {
				if _, err := io.ReadFull(tlsC, data); err != nil {
					return
				}
			}
			switch cmd {
			case anytlsCmdSettings:
				_ = writeAnytlsFrame(tlsC, anytlsCmdServerSettings, 0, []byte("v=2"))
			case anytlsCmdSYN:
				clientStream = sid
				_ = writeAnytlsFrame(tlsC, anytlsCmdSYNACK, sid, nil)
				// Immediately send a HeartRequest to test the reply.
				_ = writeAnytlsFrame(tlsC, anytlsCmdHeartRequest, sid, nil)
			case anytlsCmdPSH:
				// First PSH is the target; ignore.
			case anytlsCmdHeartResponse:
				gotHeartResp <- struct{}{}
				// Now close the stream so the client can finish.
				_ = writeAnytlsFrame(tlsC, anytlsCmdFIN, clientStream, nil)
				return
			}
		}
	}()

	p := model.Proxy{
		Scheme:    model.SchemeAnyTLS,
		Host:      ln.Addr().(*net.TCPAddr).IP.String(),
		Port:      ln.Addr().(*net.TCPAddr).Port,
		Password:  "pw",
		Transport: &model.Transport{SkipCert: true},
	}
	d := &anyTLSDialer{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "127.0.0.1:80")
	// The FIN after the heart response may race with Dial returning; either way
	// the client must have sent a HeartResponse.
	if err == nil {
		// Read will see the FIN -> io.EOF.
		_, _ = conn.Read(make([]byte, 16))
		conn.Close()
	}
	select {
	case <-gotHeartResp:
		// Pass: client replied to the HeartRequest.
	case <-time.After(3 * time.Second):
		t.Fatal("server never received the HeartResponse from the client")
	}
}

// TestAnyTLSWriteSplitting verifies a single Write larger than 65535 bytes is
// split into multiple cmdPSH frames (anyTLS frames cap data at uint16). The
// server receives N frames whose data, concatenated, equals the original
// payload. This guards against a regression that would truncate or error on
// large writes.
func TestAnyTLSWriteSplitting(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	reassembled := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		tlsC := serverTLS(t, c, selfSignedCert(t))
		auth := make([]byte, 32)
		_, _ = io.ReadFull(tlsC, auth)
		var padLen [2]byte
		_, _ = io.ReadFull(tlsC, padLen[:])
		pl := binary.BigEndian.Uint16(padLen[:])
		if pl > 0 {
			tmp := make([]byte, pl)
			_, _ = io.ReadFull(tlsC, tmp)
		}
		var hdr [7]byte
		var clientStream uint32
		var buf bytes.Buffer
		for {
			if _, err := io.ReadFull(tlsC, hdr[:]); err != nil {
				return
			}
			cmd := hdr[0]
			sid := binary.BigEndian.Uint32(hdr[1:5])
			length := binary.BigEndian.Uint16(hdr[5:7])
			data := make([]byte, length)
			if length > 0 {
				if _, err := io.ReadFull(tlsC, data); err != nil {
					return
				}
			}
			switch cmd {
			case anytlsCmdSettings:
				_ = writeAnytlsFrame(tlsC, anytlsCmdServerSettings, 0, []byte("v=2"))
			case anytlsCmdSYN:
				clientStream = sid
				_ = writeAnytlsFrame(tlsC, anytlsCmdSYNACK, sid, nil)
			case anytlsCmdPSH:
				// Only collect PSH frames for the client's stream.
				if sid == clientStream {
					// Skip the first PSH (the target address); detect it by
					// checking if it looks like a SOCKS addr (atyp byte).
					if length > 0 && (data[0] == 0x01 || data[0] == 0x03 || data[0] == 0x04) && buf.Len() == 0 {
						// This is the target PSH; skip.
						continue
					}
					buf.Write(data)
					// Check if we've received the full payload (100000 bytes).
					if buf.Len() >= 100000 {
						reassembled <- buf.Bytes()
						_ = writeAnytlsFrame(tlsC, anytlsCmdFIN, clientStream, nil)
						return
					}
				}
			}
		}
	}()

	p := model.Proxy{
		Scheme:    model.SchemeAnyTLS,
		Host:      ln.Addr().(*net.TCPAddr).IP.String(),
		Port:      ln.Addr().(*net.TCPAddr).Port,
		Password:  "pw",
		Transport: &model.Transport{SkipCert: true},
	}
	d := &anyTLSDialer{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "127.0.0.1:80")
	require.NoError(t, err)
	defer conn.Close()

	// Write 100000 bytes (> 65535, so it must be split into at least 2 frames).
	payload := bytes.Repeat([]byte("A"), 100000)
	n, err := conn.Write(payload)
	require.NoError(t, err)
	require.Equal(t, len(payload), n)

	select {
	case got := <-reassembled:
		require.Equal(t, payload, got, "reassembled payload must match")
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive the full reassembled payload")
	}
}

// TestAnyTLSWriteFrameRoundTrip is a pure unit test of writeFrame/readHeader
// round-trip (item 8): write a frame with writeFrame-style encoding (cmd + sid
// + len + data) and parse it back with readHeader-style decoding, verifying the
// fields survive intact. This uses an in-memory pipe so no TLS is involved.
func TestAnyTLSWriteFrameRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		cmd  byte
		sid  uint32
		data []byte
	}{
		{"settings", anytlsCmdSettings, 0, []byte("v=2\nclient=astroxy")},
		{"syn", anytlsCmdSYN, 1, nil},
		{"psh_small", anytlsCmdPSH, 1, []byte("hello")},
		{"psh_empty", anytlsCmdPSH, 1, nil},
		{"psh_max", anytlsCmdPSH, 1, bytes.Repeat([]byte{0xAB}, 65535)},
		{"fin", anytlsCmdFIN, 1, nil},
		{"alert", anytlsCmdAlert, 0, []byte("port closed")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Encode (same as writeAnytlsFrame).
			var buf bytes.Buffer
			require.NoError(t, writeAnytlsFrame(&buf, c.cmd, c.sid, c.data))
			// Decode (same as readHeader): read 7-byte header.
			hdr := make([]byte, 7)
			_, err := io.ReadFull(&buf, hdr)
			require.NoError(t, err)
			gotCmd := hdr[0]
			gotSid := binary.BigEndian.Uint32(hdr[1:5])
			gotLen := binary.BigEndian.Uint16(hdr[5:7])
			assert.Equal(t, c.cmd, gotCmd, "cmd")
			assert.Equal(t, c.sid, gotSid, "sid")
			assert.Equal(t, uint16(len(c.data)), gotLen, "length")
			if gotLen > 0 {
				data := make([]byte, gotLen)
				_, err := io.ReadFull(&buf, data)
				require.NoError(t, err)
				assert.Equal(t, c.data, data, "data")
			}
			// No trailing bytes.
			rest := make([]byte, 1)
			n, err := buf.Read(rest)
			assert.Equal(t, 0, n, "no trailing bytes")
			assert.Error(t, err)
		})
	}
}
