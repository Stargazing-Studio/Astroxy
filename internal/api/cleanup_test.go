package api

import (
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
)

func TestCleanupSettingsPartialSaveValidationAndReload(t *testing.T) {
	s, _, _, auth := newServer(t, func(c *config.Config) { policy := config.DefaultCleanup(); c.Scheduler.Cleanup = &policy })
	token, _ := issueTestSession(t, s, auth, "admin", "admin")
	w := do(s, "PUT", "/api/config", token, []byte(`{"cleanup":{"enabled":false,"failures":4,"afterSeconds":3600,"cooldownSeconds":7200}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	w = do(s, "PUT", "/api/config", token, []byte(`{"systemName":"renamed"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	want := *s.cfg.Scheduler.Cleanup
	require.False(t, want.Enabled)
	require.Equal(t, 4, want.Failures)
	for _, body := range []string{`{"cleanup":null}`, `{"cleanup":{"failures":1}}`, `{"cleanup":{"afterSeconds":-1}}`, `{"cleanup":{"cooldownSeconds":1.5}}`} {
		w = do(s, "PUT", "/api/config", token, []byte(body))
		require.Equal(t, 400, w.Code, w.Body.String())
		require.Equal(t, want, *s.cfg.Scheduler.Cleanup)
	}
	saved, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Equal(t, want, *saved.Scheduler.Cleanup)
	w = do(s, "GET", "/api/nodes/cleanup-status", token)
	require.Equal(t, 200, w.Code, w.Body.String())
}
