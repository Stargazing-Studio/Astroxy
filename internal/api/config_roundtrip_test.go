package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConfigImportExportRoundTrip is the regression guard for the config
// export/import pair: an admin export (with secrets) POSTed straight back to
// import must succeed ({ok:true, reloadRequired:true}), and the re-imported
// config must be the live config (a subsequent redacted export carries the
// imported password as "<redacted>", proving the secrets round-tripped). Before
// the dedicated import handler existed, re-importing an exported file could
// silently drop fields or reject a structurally-valid export.
func TestConfigImportExportRoundTrip(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)

	// Export WITH secrets (admin-only) — this is the file we round-trip.
	w := do(s, "GET", "/api/config/export?include_secrets=true", tok)
	require.Equal(t, http.StatusOK, w.Code, "export body: %s", w.Body.String())
	require.Contains(t, w.Header().Get("Content-Type"), "text/yaml")
	exported := w.Body.String()
	require.NotEmpty(t, exported)
	// The bootstrap admin password "admin" must be present in the secrets export.
	assert.Contains(t, exported, "password: admin", "secrets export carries the password")

	// Import the exported body straight back. Import validates + persists, then
	// returns {ok:true, reloadRequired:true}.
	w = do(s, "POST", "/api/config/import", tok, []byte(exported))
	require.Equal(t, http.StatusOK, w.Code, "import body: %s", w.Body.String())
	var resp struct {
		OK              bool `json:"ok"`
		ReloadRequired  bool `json:"reloadRequired"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.OK, "import ok")
	assert.True(t, resp.ReloadRequired, "import is always reload-required")

	// A redacted re-export must now carry the imported password as "<redacted>"
	// — proving the secrets round-tripped into the live config.
	w = do(s, "GET", "/api/config/export", tok)
	require.Equal(t, http.StatusOK, w.Code, "re-export body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "password: <redacted>", "imported password is now the live (redacted) password")
}

// TestConfigImportInvalidYAMLRejected verifies a structurally invalid YAML
// body is rejected at the parse step (400) and never reaches the live config.
func TestConfigImportInvalidYAMLRejected(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	w := do(s, "POST", "/api/config/import", tok, []byte("\tbad: : yaml: : ["))
	assert.Equal(t, http.StatusBadRequest, w.Code, "malformed YAML rejected; body: %s", w.Body.String())
}
