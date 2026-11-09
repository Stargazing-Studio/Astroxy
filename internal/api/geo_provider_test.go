package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGeoProviderChangesRemainPendingUntilRestart(t *testing.T) {
	s, _, _, a := newServer(t)
	token, _ := issueTestSession(t, s, a, "geo-operator", "operator")
	for _, tc := range []struct {
		body    string
		pending bool
	}{
		{`{"geoIPDatabase":"ipinfo"}`, true},
		{`{"systemName":"Geo Review"}`, true},
		{`{"geoIPDatabase":"maxmind"}`, false},
		{`{"geoIPDatabase":"ip2location"}`, true},
	} {
		w := do(s, http.MethodPut, "/api/config", token, []byte(tc.body))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var result struct {
			RequiresReload bool `json:"requiresReload"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, tc.pending, result.RequiresReload)
		get := do(s, http.MethodGet, "/api/config", token, nil)
		require.NoError(t, json.Unmarshal(get.Body.Bytes(), &result))
		require.Equal(t, tc.pending, result.RequiresReload)
	}
}
