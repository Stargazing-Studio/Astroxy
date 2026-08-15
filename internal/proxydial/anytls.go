package proxydial

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// anyTLSDialer implements the anyTLS client protocol (see
// https://github.com/anytls/anytls-go docs/protocol.md, used here as a
// protocol-spec reference; this is an independent in-package implementation —
// no third-party anytls code is vendored).
//
// Wire format:
//  1. TLS 1.3 dial to the node (ALPN "anytls").
//  2. Auth opener:  sha256(password)[32] + padding0 length[uint16 BE] + padding0.
//     We send padding0 length = 0 (server accepts it).
//  3. Session frames, each:  command[1] + streamId[uint32 BE] + len[uint16 BE] + data.
//     Client sends cmdSettings first (streamId 0), data =
//     "v=2\nclient=<name>\npadding-md5=<md5 of the padding scheme>".
//  4. Open a stream (streamId 1) with cmdSYN.
//  5. On that stream send the SOCKS target address (atyp+addr+port) via cmdPSH.
//  6. The server replies with cmdSYNACK for streamId 1 on success (or cmdAlert
//     on failure); subsequent cmdPSH frames carry the target's response.
//
// The returned net.Conn demuxes stream 1 out of the multiplexed session: Write
// emits cmdPSH frames for stream 1, Read reads frames until it finds a cmdPSH
// for stream 1 (its data is returned), cmdFIN ends the stream (io.EOF), and
// cmdAlert/cmdSYNACK-with-data are surfaced as errors.
type anyTLSDialer struct{}

// anyTLS session frame commands (from frame.go).
const (
	anytlsCmdWaste               = 0
	anytlsCmdSYN                 = 1
	anytlsCmdPSH                 = 2
	anytlsCmdFIN                 = 3
	anytlsCmdSettings            = 4
	anytlsCmdAlert               = 5
	anytlsCmdUpdatePaddingScheme = 6
	anytlsCmdSYNACK              = 7
	anytlsCmdHeartRequest        = 8
	anytlsCmdHeartResponse       = 9
	anytlsCmdServerSettings      = 10
)

// anytlsDefaultPaddingScheme is the anyTLS default padding scheme. Its md5 is
// sent in cmdSettings so the server does not flag a padding mismatch. Mirrors
// the scheme shipped by the reference implementation.
var anytlsDefaultPaddingScheme = []byte("stop=8\n" +
	"0=30-30\n" +
	"1=100-400\n" +
	"2=400-500,c,500-1000,c,500-1000,c,500-1000,c,500-1000\n" +
	"3=9-9,500-1000\n" +
	"4=500-1000\n" +
	"5=500-1000\n" +
	"6=500-1000\n" +
	"7=500-1000")

// Dial dials target through the anyTLS node p.
func (d *anyTLSDialer) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	host, portStr, err := splitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("anytls: bad target %q: %w", target, err)
	}
	sni := p.Host
	skipCert := false
	if t := p.Transport; t != nil {
		if t.SNI != "" {
			sni = t.SNI
		}
		skipCert = t.SkipCert
	}
	if p.Port <= 0 {
		return nil, fmt.Errorf("anytls: bad port %d", p.Port)
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	nd := net.Dialer{}
	raw, err := nd.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("anytls: dial %s: %w", addr, err)
	}
	tlsCfg := &tls.Config{
		ServerName:         sni,
		InsecureSkipVerify: skipCert,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{"anytls"},
	}
	tlsConn := tls.Client(raw, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("anytls: tls handshake: %w", err)
	}

	// Auth opener: sha256(password)[32] + uint16BE(0).
	sum := sha256.Sum256([]byte(p.Password))
	auth := make([]byte, 0, 32+2)
	auth = append(auth, sum[:]...)
	auth = append(auth, 0, 0) // padding0 length = 0
	if _, err := tlsConn.Write(auth); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("anytls: write auth: %w", err)
	}

	c := &anytlsConn{raw: tlsConn, streamID: 1}

	// cmdSettings (stream 0): v=2\nclient=astroxy/1.0\npadding-md5=<md5>.
	padMD5 := fmt.Sprintf("%x", md5.Sum(anytlsDefaultPaddingScheme))
	settings := "v=2\nclient=astroxy/1.0\npadding-md5=" + padMD5
	if err := c.writeFrame(anytlsCmdSettings, 0, []byte(settings)); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("anytls: write settings: %w", err)
	}
	// Open stream 1 (cmdSYN).
	if err := c.writeFrame(anytlsCmdSYN, c.streamID, nil); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("anytls: write syn: %w", err)
	}
	// Target address on stream 1 (cmdPSH with SOCKS atyp+addr+port).
	atyp, addrBuf, err := socksAddr(host, portStr)
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("anytls: encode addr: %w", err)
	}
	targetBuf := make([]byte, 0, 1+len(addrBuf))
	targetBuf = append(targetBuf, atyp)
	targetBuf = append(targetBuf, addrBuf...)
	if err := c.writeFrame(anytlsCmdPSH, c.streamID, targetBuf); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("anytls: write target: %w", err)
	}
	// Wait for the server's SYNACK on stream 1 (or an alert / FIN).
	if err := c.awaitConnect(ctx); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("anytls: connect: %w", err)
	}
	return c, nil
}

// anytlsConn demuxes a single stream out of the multiplexed anyTLS session. It
// is minimal: it handles exactly one outbound stream (streamID) and reads
// frames from the underlying TLS conn, surfacing data for that stream and
// treating FIN as EOF. Control frames the client does not need (settings,
// padding updates, heartbeats) are consumed and answered where required.
type anytlsConn struct {
	raw      net.Conn
	streamID uint32

	mu       sync.Mutex
	readBuf  []byte // buffered cmdPSH data for our stream
	readErr  error  // sticky error / io.EOF once stream ended
	deadline time.Time

	writeMu sync.Mutex // guards all writes to raw (tls.Conn is not concurrent-write safe)
}

// writeFrame writes a single session frame. Control frames are written with a
// short write deadline; data frames inherit the conn deadline. All writes are
// serialized via writeMu because tls.Conn does not support concurrent writes
// (a cmdHeartResponse from the Read goroutine can race with a cmdPSH from Write).
func (c *anytlsConn) writeFrame(cmd byte, sid uint32, data []byte) error {
	hdr := [7]byte{cmd, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(hdr[1:5], sid)
	binary.BigEndian.PutUint16(hdr[5:7], uint16(len(data)))
	c.mu.Lock()
	dl := c.deadline
	c.mu.Unlock()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !dl.IsZero() {
		_ = c.raw.SetWriteDeadline(dl)
	} else {
		_ = c.raw.SetWriteDeadline(time.Now().Add(10 * time.Second))
	}
	if _, err := c.raw.Write(hdr[:]); err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := c.raw.Write(data); err != nil {
			return err
		}
	}
	_ = c.raw.SetWriteDeadline(time.Time{})
	return nil
}

// readHeader reads one 7-byte frame header.
func (c *anytlsConn) readHeader() (cmd byte, sid uint32, length uint16, err error) {
	var hdr [7]byte
	if _, err = io.ReadFull(c.raw, hdr[:]); err != nil {
		return 0, 0, 0, err
	}
	cmd = hdr[0]
	sid = binary.BigEndian.Uint32(hdr[1:5])
	length = binary.BigEndian.Uint16(hdr[5:7])
	return cmd, sid, length, nil
}

// awaitConnect reads frames until stream 1 is confirmed open (cmdSYNACK with no
// data) or a failure arrives (cmdAlert, or cmdSYNACK carrying an error string,
// or cmdFIN). Control frames are consumed. Any data already received for our
// stream (cmdPSH) before/with the SYNACK is buffered for the first Read.
func (c *anytlsConn) awaitConnect(ctx context.Context) error {
	if dl, ok := ctx.Deadline(); ok {
		_ = c.raw.SetReadDeadline(dl)
	} else {
		_ = c.raw.SetReadDeadline(time.Now().Add(15 * time.Second))
	}
	defer c.raw.SetReadDeadline(time.Time{})

	// Watch ctx.Done(): when the context is cancelled, set a short read deadline
	// to unblock any in-flight read. Without this, a cancelled context would
	// block until the original deadline expires.
	ctxDone := make(chan struct{})
	defer close(ctxDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = c.raw.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		case <-ctxDone:
		}
	}()

	for {
		cmd, sid, length, err := c.readHeader()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		data := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(c.raw, data); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
		}
		switch cmd {
		case anytlsCmdSYNACK:
			if sid != c.streamID {
				continue
			}
			if length > 0 {
				return fmt.Errorf("server: %s", string(data))
			}
			return nil // connected
		case anytlsCmdPSH:
			if sid == c.streamID {
				c.mu.Lock()
				c.readBuf = append(c.readBuf, data...)
				c.mu.Unlock()
			}
		case anytlsCmdFIN:
			if sid == c.streamID {
				c.mu.Lock()
				c.readErr = io.EOF
				c.mu.Unlock()
				return io.EOF
			}
		case anytlsCmdAlert:
			return fmt.Errorf("alert: %s", string(data))
		case anytlsCmdHeartRequest:
			// Best-effort keepalive reply. Safe under writeMu.
			_ = c.writeFrame(anytlsCmdHeartResponse, sid, nil)
		case anytlsCmdWaste, anytlsCmdSettings, anytlsCmdServerSettings,
			anytlsCmdUpdatePaddingScheme, anytlsCmdHeartResponse, anytlsCmdSYN:
			// Control/other: consume and ignore.
		}
	}
}

// Read implements net.Conn. It returns buffered stream data, or reads more
// frames until data for our stream arrives. FIN on our stream yields io.EOF.
func (c *anytlsConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.readBuf) > 0 {
		n := copy(p, c.readBuf)
		c.readBuf = c.readBuf[n:]
		c.mu.Unlock()
		return n, nil
	}
	if c.readErr != nil {
		err := c.readErr
		c.mu.Unlock()
		return 0, err
	}
	c.mu.Unlock()

	if !c.deadline.IsZero() {
		_ = c.raw.SetReadDeadline(c.deadline)
	} else {
		_ = c.raw.SetReadDeadline(time.Time{})
	}
	for {
		cmd, sid, length, err := c.readHeader()
		if err != nil {
			c.mu.Lock()
			c.readErr = err
			c.mu.Unlock()
			return 0, err
		}
		data := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(c.raw, data); err != nil {
				c.mu.Lock()
				c.readErr = err
				c.mu.Unlock()
				return 0, err
			}
		}
		switch cmd {
		case anytlsCmdPSH:
			if sid == c.streamID {
				n := copy(p, data)
				if n < len(data) {
					c.mu.Lock()
					c.readBuf = append(c.readBuf, data[n:]...)
					c.mu.Unlock()
				}
				return n, nil
			}
		case anytlsCmdFIN:
			if sid == c.streamID {
				c.mu.Lock()
				c.readErr = io.EOF
				c.mu.Unlock()
				return 0, io.EOF
			}
		case anytlsCmdAlert:
			c.mu.Lock()
			c.readErr = fmt.Errorf("alert: %s", string(data))
			c.mu.Unlock()
			return 0, c.readErr
		case anytlsCmdHeartRequest:
			_ = c.writeFrame(anytlsCmdHeartResponse, sid, nil)
		case anytlsCmdWaste, anytlsCmdSettings, anytlsCmdServerSettings,
			anytlsCmdUpdatePaddingScheme, anytlsCmdHeartResponse, anytlsCmdSYNACK, anytlsCmdSYN:
			// ignore
		}
	}
}

// Write implements net.Conn, emitting cmdPSH frames for our stream.
func (c *anytlsConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	// anyTLS frames cap data at uint16 (65535). Split large writes.
	off := 0
	for off < len(p) {
		end := off + 65535
		if end > len(p) {
			end = len(p)
		}
		if err := c.writeFrame(anytlsCmdPSH, c.streamID, p[off:end]); err != nil {
			return off, err
		}
		off = end
	}
	return len(p), nil
}

// Close sends cmdFIN for our stream (best-effort) and closes the TLS conn.
func (c *anytlsConn) Close() error {
	_ = c.writeFrame(anytlsCmdFIN, c.streamID, nil)
	return c.raw.Close()
}

func (c *anytlsConn) LocalAddr() net.Addr  { return c.raw.LocalAddr() }
func (c *anytlsConn) RemoteAddr() net.Addr { return c.raw.RemoteAddr() }

func (c *anytlsConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	_ = c.raw.SetReadDeadline(t)
	_ = c.raw.SetWriteDeadline(t)
	return nil
}

func (c *anytlsConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return c.raw.SetReadDeadline(t)
}

func (c *anytlsConn) SetWriteDeadline(t time.Time) error {
	return c.raw.SetWriteDeadline(t)
}
