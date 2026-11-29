package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestConnectionBudgetSettingsAndZeroRetries(t *testing.T) {
	s, _, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	w := do(s, "PUT", "/api/config", token, []byte(`{"connectTimeoutSeconds":12,"hedgeDelayMilliseconds":150,"maxRetries":0,"retryDelay":0}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"requiresReload":false`)
	c, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Equal(t, 12, c.Entry.ConnectTimeoutS)
	require.Equal(t, 150, c.Entry.HedgeDelayMs)
	require.Zero(t, c.MaxRetries)
	require.Zero(t, c.RetryDelayMs)
	for _, body := range []string{`{"connectTimeoutSeconds":301}`, `{"hedgeDelayMilliseconds":1}`, `{"hedgeDelayMilliseconds":-1}`, `{"maxRetries":-1}`, `{"maxRetries":11}`} {
		w := do(s, "PUT", "/api/config", token, []byte(body))
		require.Equal(t, 400, w.Code, w.Body.String())
		require.Equal(t, 12, s.cfg.Entry.ConnectTimeoutS)
		require.Zero(t, s.cfg.MaxRetries)
	}
}
