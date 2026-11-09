package checker

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// R11: a UDP-only QUIC node (hysteria2/tuic) must not be killed by the TCP
// prerequisite. When the TCP dial fails the protocol prober must still run and
// decide liveness from its own handshake.
func TestReviewUDPProtocolsReachProtocolProbe(t *testing.T) {
	for _, scheme := range []string{model.SchemeHysteria2, model.SchemeTUIC} {
		t.Run(scheme, func(t *testing.T) {
			p := mkProxy("192.0.2.1", 443, scheme)
			d := &stubDoer{}
			c := New(1, 1, "http://example.com", 100,
				WithDialer(&stubDialer{fail: map[string]error{
					net.JoinHostPort(p.Host, "443"): errors.New("TCP refused; UDP service is available"),
				}}),
				WithDoer(d),
			)
			c.Check(context.Background(), []model.Proxy{p})
			assert.Positive(t, atomic.LoadInt32(&d.probes), "TCP prerequisite prevents QUIC probe")
		})
	}
}

// R12: a proxy that answers a probe with 407 has not proven the target is
// reachable, so it must not be marked healthy.
func TestReviewAuthenticationFailureMustNotBeHealthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
		_, _ = w.Write([]byte("proxy authentication required"))
	}))
	defer srv.Close()
	host, portString, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portString)
	require.NoError(t, err)
	c := New(1, 1, "http://example.invalid/check", 100, WithEchoURLs(nil))
	checked := c.Check(context.Background(), []model.Proxy{mkProxy(host, port, model.SchemeHTTP)})
	require.Len(t, checked, 1)
	assert.False(t, checked[0].Alive, "407 response incorrectly proves target reachability")
}
