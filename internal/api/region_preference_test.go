package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
)

func TestPreferredRegionSettingsValidatePersistAndApply(t *testing.T) {
	s, _, _, a := newServer(t)
	token, _ := issueTestSession(t, s, a, "operator", "operator")
	var applied string
	s.onSave = func(c *config.Config) error { applied = c.PreferredRegions; return nil }
	w := do(s, http.MethodPut, "/api/config", token, []byte(`{"preferredRegions":" europe "}`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "Europe", applied)
	var response struct {
		RequiresReload bool `json:"requiresReload"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.False(t, response.RequiresReload)
	saved, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Equal(t, "Europe", saved.PreferredRegions)
	w = do(s, http.MethodPut, "/api/config", token, []byte(`{"preferredRegions":"invalid-region"}`))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, "Europe", s.cfg.PreferredRegions)
	require.Equal(t, "Europe", applied)
	w = do(s, http.MethodPut, "/api/config", token, []byte(`{"preferredRegions":""}`))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "Any", applied)
}
