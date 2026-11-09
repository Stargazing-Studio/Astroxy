package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/api"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

type regionForwarder struct{}

func (regionForwarder) Forward(_ context.Context, conn net.Conn, node model.Proxy, _ string) (uint64, uint64, error) {
	n, err := fmt.Fprintln(conn, node.ID)
	return 0, uint64(n), err
}

func TestRegionPreferenceConfigReachesLiveListeners(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	t.Cleanup(func() { _ = st.Close() })
	nodes := []model.Proxy{
		{ID: "de", Scheme: model.SchemeHTTP, Country: "DE", Enabled: true, Alive: true, LastCheck: time.Now()},
		{ID: "us", Scheme: model.SchemeHTTP, Country: "US", Enabled: true, Alive: true, LastCheck: time.Now()},
	}
	require.NoError(t, st.BulkSave(ctx, nodes))
	ports := make([]net.Listener, 2)
	for i := range ports {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		ports[i] = ln
		t.Cleanup(func() { _ = ln.Close() })
	}
	cfg := &config.Config{PreferredRegions: "Europe"}
	cfg.ApplyDefaults()
	cfg.Entry.HTTPPort = ports[0].Addr().(*net.TCPAddr).Port
	cfg.Entry.SOCKSPort = ports[1].Addr().(*net.TCPAddr).Port
	cfg.Entry.AllowPrivateTargets = true
	for _, ln := range ports {
		require.NoError(t, ln.Close())
	}
	svc := entry.New(entryRuntimeConfig(cfg), &storeNodeSource{st: st}, entry.WithForwarder(regionForwarder{}))
	require.NoError(t, svc.Start(ctx))
	t.Cleanup(svc.Stop)
	path := filepath.Join(t.TempDir(), "config.yaml")
	srv := api.New(st, nil, cfg, path, api.WithConfigSaveHook(func(updated *config.Config) error {
		svc.UpdateConfig(entryRuntimeConfig(updated))
		return nil
	}))
	check := func(want string) {
		t.Helper()
		for _, p := range []model.Proxy{
			{Scheme: model.SchemeHTTP, Host: "127.0.0.1", Port: cfg.Entry.HTTPPort},
			{Scheme: model.SchemeSocks5, Host: "127.0.0.1", Port: cfg.Entry.SOCKSPort},
		} {
			dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			conn, err := proxydial.DialContext(dialCtx, p, "example.com:443")
			cancel()
			require.NoError(t, err)
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			got, err := bufio.NewReader(conn).ReadString('\n')
			_ = conn.Close()
			require.NoError(t, err)
			require.Equal(t, want, strings.TrimSpace(got), "listener %s", p.Scheme)
		}
	}
	check("de")
	put := httptest.NewRecorder()
	srv.Router().ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(`{"preferredRegions":"North America"}`)))
	require.Equal(t, http.StatusOK, put.Code, put.Body.String())
	var result struct {
		RequiresReload bool `json:"requiresReload"`
	}
	require.NoError(t, json.Unmarshal(put.Body.Bytes(), &result))
	require.False(t, result.RequiresReload)
	check("us")
	nodes[1].Enabled = false
	require.NoError(t, st.Save(ctx, nodes[1]))
	check("de")
	saved, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, "North America", entryRuntimeConfig(saved).PreferredRegions)
	get := httptest.NewRecorder()
	srv.Router().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	body, err := io.ReadAll(get.Result().Body)
	require.NoError(t, err)
	require.Contains(t, string(body), `"preferredRegions":"North America"`)
}
