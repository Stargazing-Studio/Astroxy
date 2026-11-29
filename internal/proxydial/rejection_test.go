package proxydial

import (
	"context"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestHTTPConnectTargetRejectionClassification(t *testing.T) {
	for _, code := range []int{403, 407, 429, 502, 503, 504} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
			defer server.Close()
			host, port, _ := net.SplitHostPort(server.Listener.Addr().String())
			n, _ := strconv.Atoi(port)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			conn, err := DialContext(ctx, model.Proxy{Scheme: "http", Host: host, Port: n}, "example.com:443")
			if conn != nil {
				conn.Close()
			}
			require.Error(t, err)
			require.Equal(t, code != 407, IsTargetRejection(fmt.Errorf("wrapped: %w", err)))
		})
	}
}
