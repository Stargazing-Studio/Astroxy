package entry

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
)

// reviewPipeDialer hands back a pre-built conn (one end of a net.Pipe) so a
// dialNode test can observe exactly what bytes the forwarder sends upstream.
type reviewPipeDialer struct{ conn net.Conn }

func (d reviewPipeDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return d.conn, nil
}

// R13: an HTTPS upstream must begin with a TLS ClientHello (0x16), not a
// cleartext CONNECT.
func TestReviewHTTPSUpstreamBeginsWithTLS(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	firstByte := make(chan byte, 1)
	go func() {
		var b [1]byte
		_, _ = io.ReadFull(server, b[:])
		firstByte <- b[0]
		_ = server.Close()
	}()
	f := tcpForwarder{dialer: reviewPipeDialer{client}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _ = f.dialNode(ctx, model.Proxy{Host: "review", Port: 443, Scheme: model.SchemeHTTPS}, "example.com:443")
	assert.Equal(t, byte(0x16), <-firstByte, "HTTPS upstream sent plaintext CONNECT instead of TLS ClientHello")
}

// R28: bytes that arrive in the same read as the CONNECT reply header must be
// preserved for the tunnel, not swallowed by the reply reader's buffer.
func TestReviewHTTPConnectPreservesEarlyServerPayload(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		_, _ = server.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\nserver-first-payload"))
		_ = server.Close()
		close(done)
	}()
	tunnel, err := readHTTPConnectReply(client)
	require.NoError(t, err)
	got, err := io.ReadAll(tunnel)
	require.NoError(t, err)
	<-done
	assert.Equal(t, "server-first-payload", string(got), "buffered tunnel bytes lost after CONNECT header")
}

// R14: a cancelled entry handshake must return without the client socket having
// to be forcibly closed from the outside.
func TestReviewCancelledEntryHandshakeMustReturn(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	s := New(Config{}, &stubSource{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.serveHTTPConn(ctx, server); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		_ = client.Close()
		<-done
		t.Error("cancelled entry handshake blocked until client socket was forcibly closed")
	}
}

// R27: a retry that switches nodes must leave the active-connection counters
// balanced for both the abandoned and the retry node.
func TestReviewRetryBalancesActiveCounters(t *testing.T) {
	r := newStubRecorder()
	src := &stubSource{nodes: []model.Proxy{{ID: "a"}, {ID: "b"}}}
	f := &stubForwarder{errFor: map[string]error{"a": errors.New("dial failed")}}
	s := New(Config{MaxRetries: 1}, src, WithRecorder(r), WithForwarder(f))
	s.handleConnection(context.Background(), &fakeConn{}, "example.com:443", "", nil)
	assert.Equal(t, 1, r.Successes("b"))
	assert.Zero(t, r.Actives("a"), "initial node double-decremented")
	assert.Zero(t, r.Actives("b"), "retry target leaked active count")
}

// R22: the retry path must go through the sticky lease table — rotating to a
// node that shares the account's egress IP and updating the lease — instead of
// silently moving to a different egress IP behind the lease's back.
func TestReviewRetryUsesStickyRotation(t *testing.T) {
	const acct = "acct-1"
	r := newStubRecorder()
	src := &stubSource{nodes: []model.Proxy{
		{ID: "a", EgressIP: "1.1.1.1"},
		{ID: "b", EgressIP: "1.1.1.1"},
	}}
	f := &stubForwarder{errFor: map[string]error{"a": errors.New("dial failed")}}
	cfg := Config{MaxRetries: 1, Sticky: StickyConfig{Enabled: true, TTLSeconds: 3600}}
	s := New(cfg, src, WithRecorder(r), WithForwarder(f))
	// Seed a live lease pinning the account to node a. Both nodes share egress
	// IP 1.1.1.1, so the retry must rotate to b (same IP) rather than a fresh IP.
	s.sticky.CreateLease(acct, sticky.Lease{
		NodeID:      "a",
		EgressIP:    "1.1.1.1",
		ExpiryNs:    time.Now().Add(time.Hour).UnixNano(),
		CreatedAtNs: time.Now().UnixNano(),
	})

	s.handleConnection(context.Background(), &fakeConn{}, "example.com:443", acct, nil)

	assert.Equal(t, 1, r.Successes("b"), "retry should land on the same-egress-IP node b")
	lease, ok := s.sticky.GetLease(acct)
	require.True(t, ok)
	assert.Equal(t, "b", lease.NodeID, "lease was not updated to the retry node")
	assert.Equal(t, "1.1.1.1", lease.EgressIP, "same-IP rotation must keep the egress IP")
	assert.Zero(t, r.Actives("a"))
	assert.Zero(t, r.Actives("b"))
}
