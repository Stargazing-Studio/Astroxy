package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWorkerControllerValidationAndSourceFallback(t *testing.T) {
	cfg := WorkerConfig{FetchAllowedCIDRs: []string{"127.0.0.1/32"}, ID: strings.Repeat("a", 48), Token: strings.Repeat("b", 48), Controller: "http://remote.example"}
	_, err := NewWorker(cfg)
	require.Error(t, err)
	cfg.Controller = "https://owner:secret@controller.example"
	_, err = NewWorker(cfg)
	require.Error(t, err)
	cfg.Controller = "https://controller.example"
	cfg.SourceIPURLs = []string{"https://echo.example"}
	w, err := NewWorker(cfg)
	require.NoError(t, err)
	defer w.Client.CloseIdleConnections()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "offline", 503) }))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, "fl=abc\nip=203.0.113.2\n") }))
	defer second.Close()
	w.Config.SourceIPURLs = []string{first.URL, second.URL}
	ip, err := w.SourceIP(context.Background())
	require.NoError(t, err)
	require.Equal(t, "203.0.113.2", ip)
	require.Nil(t, w.Client.Transport.(*http.Transport).Proxy, "source discovery must not inherit an environment proxy")
}

func TestWorkerDrainsQueuedBatchesWithoutFixedDelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	var reports atomic.Int32
	var controller *httptest.Server
	controller = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ip":
			fmt.Fprint(w, "203.0.113.2")
		case strings.HasSuffix(r.URL.Path, "/settings"):
			json.NewEncoder(w).Encode(RuntimeSettings{Enabled: true, SourceIPURLs: []string{controller.URL + "/ip"}})
		case strings.HasSuffix(r.URL.Path, "/heartbeat"):
			w.WriteHeader(204)
		case strings.HasSuffix(r.URL.Path, "/claim"):
			json.NewEncoder(w).Encode(Assignment{RunID: "run", LeaseID: "lease", SourceIP: "203.0.113.2", Parameters: Parameters{Targets: []string{controller.URL}}, Work: []Work{{Ref: Ref{ID: "skip", Hash: "hash"}, Skip: "unsupported"}}})
		case strings.HasSuffix(r.URL.Path, "/report"):
			w.WriteHeader(204)
			if reports.Add(1) == 3 {
				cancel()
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer controller.Close()
	worker, err := NewWorker(WorkerConfig{FetchAllowedCIDRs: []string{"127.0.0.1/32"}, Controller: controller.URL, ID: strings.Repeat("a", 48), Token: strings.Repeat("b", 48)})
	require.NoError(t, err)
	err = worker.Run(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, int32(3), reports.Load())
}

func TestRemoteSettingsCannotGrantPrivateFetchPermission(t *testing.T) {
	var requests atomic.Int32
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); fmt.Fprint(w, "203.0.113.1") }))
	defer echo.Close()
	w, err := NewWorker(WorkerConfig{Controller: "https://controller.example", ID: strings.Repeat("a", 48), Token: strings.Repeat("b", 48)})
	require.NoError(t, err)
	defer w.sourceClient.CloseIdleConnections()
	w.Config.SourceIPURLs = []string{echo.URL}
	_, err = w.SourceIP(context.Background())
	require.Error(t, err)
	require.Zero(t, requests.Load())
}
