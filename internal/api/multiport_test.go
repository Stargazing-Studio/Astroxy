package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/stretchr/testify/require"
)

func TestMultiPortConfigValidationAndRestartState(t *testing.T) {
	s, _, _, a := newServer(t)
	token, _ := issueTestSession(t, s, a, "range-operator", "operator")
	s.entry = entry.New(entry.Config{}, nil)
	for _, tc := range []struct {
		body    string
		code    int
		pending bool
	}{
		{`{"enableMultiPort":true,"portRangeStart":0,"portRangeEnd":10002}`, 400, false},
		{`{"enableMultiPort":true,"portRangeStart":10000.5,"portRangeEnd":10002}`, 400, false},
		{`{"enableMultiPort":true,"portRangeStart":10000,"portRangeEnd":10002}`, 200, true},
		{`{"systemName":"Range Review"}`, 200, true},
		{`{"enableMultiPort":false}`, 200, false},
		{`{"enableMultiPort":true,"portRangeStart":10000,"portRangeEnd":10000}`, 200, true},
	} {
		w := do(s, http.MethodPut, "/api/config", token, []byte(tc.body))
		require.Equal(t, tc.code, w.Code, w.Body.String())
		get := do(s, http.MethodGet, "/api/config", token, nil)
		var result struct {
			RequiresReload bool `json:"requiresReload"`
		}
		require.NoError(t, json.Unmarshal(get.Body.Bytes(), &result))
		require.Equal(t, tc.pending, result.RequiresReload)
		health := do(s, http.MethodGet, "/api/health", "", nil)
		var status struct {
			Listener entry.ListenerStatus `json:"listener"`
		}
		require.NoError(t, json.Unmarshal(health.Body.Bytes(), &status))
		require.False(t, status.Listener.HTTP)
		require.False(t, status.Listener.SOCKS)
		require.NotNil(t, status.Listener.MixedPorts)
		require.Empty(t, status.Listener.MixedPorts, "saved range must not appear as already listening")
	}
}
