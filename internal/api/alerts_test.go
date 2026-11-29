package api

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAlertSettingsPermissionsRedactionAndStatus(t *testing.T) {
	s, _, _, auth := newServer(t)
	admin, _ := issueTestSession(t, s, auth, "owner", "admin")
	operator, _ := issueTestSession(t, s, auth, "ops", "operator")
	require.Contains(t, do(s, "GET", "/api/config", admin, nil).Body.String(), `"rules":[]`)
	body := []byte(`{"alerts":{"enabled":true,"url":"https://receiver.example/hook?token=private-token","rules":[{"name":"pool","kind":"pool_low","threshold":3,"forSeconds":60}]}}`)
	w := do(s, "PUT", "/api/config", operator, body)
	require.Equal(t, 403, w.Code)
	w = do(s, "PUT", "/api/config", admin, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	w = do(s, "GET", "/api/config", operator, nil)
	require.NotContains(t, w.Body.String(), "receiver.example")
	w = do(s, "GET", "/api/config/export", admin, nil)
	require.NotContains(t, w.Body.String(), "private-token")
	require.Contains(t, w.Body.String(), "<redacted>")
	w = do(s, "GET", "/api/alerts", admin, nil)
	require.Equal(t, 200, w.Code)
	w = do(s, "GET", "/api/alerts", operator, nil)
	require.Equal(t, 403, w.Code)
	w = do(s, "GET", "/api/alerts", "", nil)
	require.Equal(t, 401, w.Code)
	w = do(s, "PUT", "/api/config", admin, []byte(`{"alerts":null}`))
	require.Equal(t, 400, w.Code)
}
