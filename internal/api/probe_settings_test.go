package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/stretchr/testify/require"
)

func TestProbeWebSettingsReloadWithoutWorkerRestart(t *testing.T) {
	s, _, _, authenticator := newServer(t)
	admin, _ := issueTestSession(t, s, authenticator, "owner", "admin")
	controller := httptest.NewServer(s.Router())
	defer controller.Close()
	var requests atomic.Int32
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/first" {
			fmt.Fprint(w, "203.0.113.1")
		} else {
			fmt.Fprint(w, "203.0.113.2")
		}
	}))
	defer echo.Close()
	a := probe.Agent{Name: "regional", Controller: controller.URL, SourceIPURLs: []string{echo.URL + "/first"}, Targets: []string{echo.URL + "/target"}, EchoURLs: []string{}, TimeoutS: 3, Concurrency: 1}
	body, err := json.Marshal(a)
	require.NoError(t, err)
	r := do(s, "POST", "/api/probes", admin, body)
	require.Equal(t, 201, r.Code, r.Body.String())
	var created struct {
		Agent  probe.Agent        `json:"agent"`
		Config probe.WorkerConfig `json:"config"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &created))
	a = created.Agent
	require.Equal(t, a.Controller, created.Config.Controller)
	require.Equal(t, a.SourceIPURLs, created.Config.SourceIPURLs)
	created.Config.FetchAllowedCIDRs = []string{"127.0.0.1/32"}
	created.Config.ProxyAllowedCIDRs = []string{"127.0.0.1/32"}
	w, err := probe.NewWorker(created.Config)
	require.NoError(t, err)
	defer w.Client.CloseIdleConnections()
	ctx := context.Background()
	require.NoError(t, w.Cycle(ctx))
	list, err := s.probes().List(ctx)
	require.NoError(t, err)
	require.Equal(t, "203.0.113.1", list[0].SourceIP)
	update := func() {
		t.Helper()
		body, err := json.Marshal(a)
		require.NoError(t, err)
		r := do(s, "PUT", "/api/probes/"+a.ID, admin, body)
		require.Equal(t, 204, r.Code, r.Body.String())
	}
	a.SourceIPURLs = []string{echo.URL + "/second"}
	update()
	require.NoError(t, w.Cycle(ctx))
	list, err = s.probes().List(ctx)
	require.NoError(t, err)
	require.Equal(t, "203.0.113.2", list[0].SourceIP)
	a.Enabled = false
	update()
	count := requests.Load()
	require.NoError(t, w.Cycle(ctx))
	require.Equal(t, count, requests.Load(), "disabled probe must not perform source lookups")
	require.Equal(t, 403, do(s, "POST", "/api/probe-worker/"+a.ID+"/claim", created.Config.Token).Code)
	a.Enabled = true
	update()
	require.NoError(t, w.Cycle(ctx))
	require.Greater(t, requests.Load(), count)
	r = do(s, "POST", "/api/probes/"+a.ID+"/token", admin)
	require.Equal(t, 200, r.Code, r.Body.String())
	var rotated struct {
		Config probe.WorkerConfig `json:"config"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &rotated))
	require.Equal(t, a.SourceIPURLs, rotated.Config.SourceIPURLs)
	require.NotEqual(t, created.Config.Token, rotated.Config.Token)
	var revoked *probe.HTTPError
	require.ErrorAs(t, w.Cycle(ctx), &revoked)
	require.Equal(t, 401, revoked.Status)
}
