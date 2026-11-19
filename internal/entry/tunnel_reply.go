package entry

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// The first tunnel I/O follows upstream setup; failed attempts never acknowledge.
type tunnelReplyConn struct {
	net.Conn
	success []byte
	failure []byte
	once    sync.Once
	started atomic.Bool
	err     error
}

func (c *tunnelReplyConn) establish() error {
	c.once.Do(func() {
		c.started.Store(true)
		_ = c.Conn.SetWriteDeadline(time.Now().Add(inboundHandshakeTimeout))
		n, err := c.Conn.Write(c.success)
		if err == nil && n != len(c.success) {
			err = io.ErrShortWrite
		}
		c.err = err
		_ = c.Conn.SetWriteDeadline(time.Time{})
	})
	return c.err
}

func (c *tunnelReplyConn) Read(p []byte) (int, error) {
	if err := c.establish(); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}
func (c *tunnelReplyConn) Write(p []byte) (int, error) {
	if err := c.establish(); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}
func (c *tunnelReplyConn) CloseWrite() error {
	if err := c.establish(); err != nil {
		return err
	}
	if writer, ok := c.Conn.(closeWriter); ok {
		return writer.CloseWrite()
	}
	return nil
}
func (c *tunnelReplyConn) Close() error {
	c.once.Do(func() {
		c.started.Store(true)
		_ = c.Conn.SetWriteDeadline(time.Now().Add(inboundHandshakeTimeout))
		_, _ = c.Conn.Write(c.failure)
		c.err = net.ErrClosed
	})
	return c.Conn.Close()
}

func httpTunnel(conn net.Conn) *tunnelReplyConn {
	return &tunnelReplyConn{Conn: conn, success: []byte("HTTP/1.1 200 Connection Established\r\n\r\n"), failure: []byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")}
}
func socksTunnel(conn net.Conn, success []byte) *tunnelReplyConn {
	return &tunnelReplyConn{Conn: conn, success: success, failure: []byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0}}
}
