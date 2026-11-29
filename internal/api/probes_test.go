package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/stretchr/testify/require"
)

func TestProbeWorkerEndToEndAndRegionalExport(t *testing.T) {
	s, st, _, authenticator := newServer(t)
	ctx := context.Background()
	admin, _ := issueTestSession(t, s, authenticator, "owner", "admin")
	var allowed atomic.Bool
	allowed.Store(true)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || !allowed.Load() {
			w.WriteHeader(403)
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		_, _ = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		_ = rw.Flush()
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return
		}
		if req.URL.Path == "/ip" {
			_, _ = fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 12\r\nConnection: close\r\n\r\n203.0.113.9\n")
		} else {
			_, _ = fmt.Fprint(conn, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
		}
	}))
	defer proxy.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(proxy.URL, "http://"))
	n, _ := strconv.Atoi(port)
	p := model.Proxy{ID: "shared-proxy", Name: "regional fixture", Host: host, Port: n, Scheme: "http", Enabled: true}
	require.NoError(t, st.Save(ctx, p))
	s.cfg.Checker.SpeedtestURL = "http://target.invalid/generate_204"
	s.cfg.Checker.SpeedtestFallbacks = nil
	s.cfg.Checker.EgressEchoURLs = []string{"http://target.invalid/ip"}
	controller := httptest.NewServer(s.Router())
	defer controller.Close()
	svc := s.probes()
	var stations []probe.Agent
	for i, sourceIP := range []string{"203.0.113.1", "203.0.113.2"} {
		a, token, err := svc.Create(ctx, probe.Agent{Name: fmt.Sprintf("region-%d", i), Region: []string{"China test", "Japan test"}[i]})
		require.NoError(t, err)
		stations = append(stations, a)
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, sourceIP) }))
		defer echo.Close()
		worker, err := probe.NewWorker(probe.WorkerConfig{ProxyAllowedCIDRs: []string{"127.0.0.1/32"}, FetchAllowedCIDRs: []string{"127.0.0.1/32"}, Controller: controller.URL, ID: a.ID, Token: token, SourceIPURLs: []string{echo.URL}})
		require.NoError(t, err)
		allowed.Store(i == 0)
		require.NoError(t, worker.Cycle(ctx))
		worker.Client.CloseIdleConnections()
	}
	matrix := do(s, "GET", "/api/probes/matrix", admin)
	require.Equal(t, 200, matrix.Code, matrix.Body.String())
	var data struct {
		Items []probe.MatrixRow `json:"items"`
	}
	require.NoError(t, json.Unmarshal(matrix.Body.Bytes(), &data))
	require.Len(t, data.Items, 1)
	require.Equal(t, "healthy", data.Items[0].Results[stations[0].ID].State)
	require.Equal(t, "unavailable", data.Items[0].Results[stations[1].ID].State)
	require.Equal(t, "203.0.113.1", data.Items[0].Results[stations[0].ID].SourceIP)
	require.Equal(t, "203.0.113.9", data.Items[0].Results[stations[0].ID].EgressIP)
	exported := do(s, "GET", "/api/probes/"+stations[0].ID+"/results?format=plain", admin)
	require.Equal(t, 200, exported.Code)
	require.Contains(t, exported.Body.String(), "http://")
	exported = do(s, "GET", "/api/probes/"+stations[1].ID+"/results?format=plain", admin)
	require.Empty(t, exported.Body.String())
	local, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.False(t, local.Alive)
	require.Zero(t, local.SuccessCount)
}

func TestProbeRBACAndScopedCredential(t *testing.T) {
	s, _, _, a := newServer(t)
	admin, _ := issueTestSession(t, s, a, "root", "admin")
	operator, _ := issueTestSession(t, s, a, "op", "operator")
	viewer, _ := issueTestSession(t, s, a, "view", "viewer")
	body := []byte(`{"name":"station","region":"Shanghai","interval_s":60}`)
	for _, token := range []string{operator, viewer} {
		r := do(s, "POST", "/api/probes", token, body)
		require.Equal(t, 403, r.Code)
	}
	r := do(s, "POST", "/api/probes", admin, body)
	require.Equal(t, 201, r.Code, r.Body.String())
	var created struct {
		Agent probe.Agent `json:"agent"`
		Token string      `json:"token"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &created))
	list := do(s, "GET", "/api/probes", viewer)
	require.Equal(t, 200, list.Code)
	require.NotContains(t, list.Body.String(), created.Token)
	require.NotContains(t, list.Body.String(), "token_hash")
	require.Equal(t, 403, do(s, "POST", "/api/probes/"+created.Agent.ID+"/check", viewer, []byte(`{}`)).Code)
	require.Equal(t, 202, do(s, "POST", "/api/probes/"+created.Agent.ID+"/check", operator, []byte(`{}`)).Code)
	require.Equal(t, 401, do(s, "POST", "/api/probe-worker/"+created.Agent.ID+"/claim", admin, []byte(`{}`)).Code)
	require.Equal(t, 401, do(s, "GET", "/api/nodes", created.Token).Code)
	heartbeat := []byte(`{"source_ip":"203.0.113.1"}`)
	require.Equal(t, 204, do(s, "POST", "/api/probe-worker/"+created.Agent.ID+"/heartbeat", created.Token, heartbeat).Code)
	require.Equal(t, 200, do(s, "POST", "/api/probes/"+created.Agent.ID+"/token", admin).Code)
	require.Equal(t, 401, do(s, "POST", "/api/probe-worker/"+created.Agent.ID+"/heartbeat", created.Token, heartbeat).Code)
}
