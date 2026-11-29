package checker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestResponseAssertions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		expected model.ProbeTarget
		valid    bool
	}{
		{"matching", 200, "trusted response", model.ProbeTarget{Status: 200, BodyContains: "trusted"}, true},
		{"portal", 200, "advertisement", model.ProbeTarget{Status: 200, BodyContains: "trusted"}, false},
		{"wrong status", 201, "trusted", model.ProbeTarget{Status: 200}, false},
		{"oversized", 200, strings.Repeat("x", 65537), model.ProbeTarget{BodyContains: "x"}, false},
		{"empty body", 204, "", model.ProbeTarget{Status: 204}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.expected.URL = "https://test.example/check"
			req, _ := http.NewRequest("GET", tc.expected.URL, nil)
			ctx := context.WithValue(context.Background(), targetsKey{}, []model.ProbeTarget{tc.expected})
			resp := &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}
			err := validateExpectedResponse(ctx, req, resp)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestTargetSnapshotDoesNotChangeDuringRun(t *testing.T) {
	c := New(1, 1, "https://old.example", 1, WithTargets([]model.ProbeTarget{{URL: "https://one.example", Status: 204}}))
	first := c.targetSnapshot()
	c.SetTargets([]model.ProbeTarget{{URL: "https://two.example", Status: 200, BodyContains: "ok"}})
	require.Equal(t, "https://one.example", first[0].URL)
	require.Equal(t, "https://two.example", c.targetSnapshot()[0].URL)
}

func TestPortalRejectedThroughRealProxyTunnel(t *testing.T) {
	for _, body := range []string{"login advertisement", "expected payload"} {
		t.Run(body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "CONNECT" {
					w.WriteHeader(405)
					return
				}
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer conn.Close()
				fmt.Fprint(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
				req, err := http.ReadRequest(rw.Reader)
				if err != nil {
					return
				}
				req.Body.Close()
				fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
			}))
			defer srv.Close()
			host, port := hostPortOf(srv.URL)
			c := New(1, 1, "http://legacy.invalid/generate_204", 1, WithTargets([]model.ProbeTarget{{URL: "http://target.invalid/content", Status: 200, BodyContains: "expected payload"}}), WithEchoURLs([]string{}))
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			out := c.Check(ctx, []model.Proxy{mkProxy(host, port, model.SchemeHTTP)})
			require.Equal(t, body == "expected payload", out[0].Alive)
			if !out[0].Alive {
				require.Contains(t, out[0].LatestError, "expected text")
			}
		})
	}
}
