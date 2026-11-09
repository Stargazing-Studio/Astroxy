package entry

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type zzPipeDialer struct{ conn net.Conn }

func (d zzPipeDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return d.conn, nil
}

// A non-2xx CONNECT reply must return an error, not panic on a nil conn.
func TestEntryNon2xxConnectReplyNoPanic(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		buf := make([]byte, 1024)
		_, _ = server.Read(buf)
		_, _ = server.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"))
		_ = server.Close()
	}()
	f := tcpForwarder{dialer: zzPipeDialer{client}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := f.dialNode(ctx, model.Proxy{Host: "review", Port: 8080, Scheme: model.SchemeHTTP}, "example.com:443")
	assert.Error(t, err)
}

// A caller-set read deadline must actually expire through connWrapper.
func TestEntryConnWrapperHonorsCallerDeadline(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	w := &connWrapper{Conn: client, done: make(chan struct{})}
	require.NoError(t, w.SetReadDeadline(time.Now().Add(150*time.Millisecond)))
	start := time.Now()
	_, err := w.Read(make([]byte, 16))
	elapsed := time.Since(start)
	require.Error(t, err)
	assert.True(t, errors.Is(err, os.ErrDeadlineExceeded), "got %v", err)
	assert.Less(t, elapsed, time.Second, "deadline ignored; blocked %v", elapsed)
}

// With no caller deadline set, a blocked Read must still be released by Close.
func TestEntryConnWrapperStopStillUnblocks(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	w := &connWrapper{Conn: client, done: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		_, _ = io.ReadFull(w, make([]byte, 4))
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, w.Close())
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not unblock a polled Read")
	}
}
