package api

import (
	"context"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/outboundengine"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

func TestEngineSkippedProbeReturnsRetryableErrorWithoutHealthWrite(t *testing.T) {
	s, st, _, _ := newServer(t)
	p := model.Proxy{ID: "node", Alive: true}
	require.NoError(t, st.Save(context.Background(), p))
	checked := p
	checked.CheckSkipped = "engine_unavailable"
	_, err := s.persistProbe(context.Background(), checked)
	require.ErrorIs(t, err, proxydial.ErrEngineUnavailable)
	require.Equal(t, 503, statusForErr(err))
	got, err := st.Get(context.Background(), p.ID)
	require.NoError(t, err)
	require.Equal(t, p, got)
}

func TestEngineSettingsAdminAndRestart(t *testing.T) {
	s, _, _, a := newServer(t)
	admin := loginOK(t, s)
	operator, _ := issueTestSession(t, s, a, "operator", "operator")
	settings := outboundengine.Config{Enabled: true, Path: filepath.Join(t.TempDir(), "sing-box.exe"), XrayPath: filepath.Join(t.TempDir(), "xray.exe"), MaxProcesses: 2, BatchSize: 64}
	body, err := json.Marshal(map[string]any{"engine": settings})
	require.NoError(t, err)
	w := do(s, "PUT", "/api/config", operator, body)
	require.Equal(t, 403, w.Code, w.Body.String())
	w = do(s, "PUT", "/api/config", admin, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"requiresReload":true`)
	w = do(s, "GET", "/api/config", admin)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"maxProcesses":2`)
	require.Contains(t, w.Body.String(), `"xrayPath"`)
	w = do(s, "GET", "/api/config", operator)
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), settings.Path)
	require.NotContains(t, w.Body.String(), settings.XrayPath)
}
