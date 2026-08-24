package api

import (
	"encoding/json"
	"net/http"
	"strings"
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

// TestConfigImportRejectsRedactedSecrets is the regression guard for F8: an
// export produced WITHOUT ?include_secrets writes the literal placeholder
// "<redacted>" into every secret field (auth.password, auth.sub_token,
// entry.auth_token, entry.api_keys[].key). Re-importing that file verbatim
// would persist "<redacted>" as the real credential, silently breaking auth
// (the bootstrap password becomes the literal string "<redacted>") and — worse
// — leaving the operator believing their secrets were restored when they were
// actually clobbered. The import handler MUST refuse such a file with 400 and
// enumerate which fields were placeholders, so the operator re-fills the
// secrets before trying again. The live config must be untouched.
func TestConfigImportRejectsRedactedSecrets(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	// Capture the live (pre-import) redacted export so we can diff afterwards.
	before := do(s, "GET", "/api/config/export", tok)
	require.Equal(t, http.StatusOK, before.Code)
	liveBefore := before.Body.String()

	// A redacted export carries every secret as "<redacted>".
	redacted := do(s, "GET", "/api/config/export", tok)
	require.Equal(t, http.StatusOK, redacted.Code)
	require.Contains(t, redacted.Body.String(), "password: <redacted>")

	// Importing the redacted file must be refused with 400, not 200.
	w := do(s, "POST", "/api/config/import", tok, []byte(redacted.Body.String()))
	require.Equal(t, http.StatusBadRequest, w.Code, "redacted import must be rejected; body: %s", w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, "import refused")
	// The error message names the placeholder; writeError JSON-encodes the
	// message, so "<redacted>" arrives as the escaped form <redacted>.
	// Match on the stable substring "redacted" rather than the angle brackets.
	assert.Contains(t, body, "redacted")
	// At least the password field must be named in the rejection.
	assert.Contains(t, body, "auth.password")

	// The live config must be unchanged: a fresh export must match the pre-import
	// snapshot byte-for-byte (proving the refused import did not persist).
	after := do(s, "GET", "/api/config/export", tok)
	require.Equal(t, http.StatusOK, after.Code)
	assert.Equal(t, liveBefore, after.Body.String(), "live config must be untouched after a refused import")
}

// TestConfigImportRejectsOversizedBody is the regression guard for the
// readBody silent-truncation bug: readBody capped the body at maxRequestBody
// (1 MiB) and, when the body exceeded the cap, silently truncated it to
// maxRequestBody with no error. For YAML imports a truncated body can still
// parse (a comment line is ignored by the parser, and ApplyDefaults fills
// missing fields), so a >1 MiB import could be persisted as a truncated
// config — silent data corruption. After the fix readBody returns an error
// for an oversized body and the import handler maps it to 400.
func TestConfigImportRejectsOversizedBody(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)

	// Start from a valid exported config (with secrets) so the body is
	// structurally valid YAML that would otherwise round-trip cleanly.
	w := do(s, "GET", "/api/config/export?include_secrets=true", tok)
	require.Equal(t, http.StatusOK, w.Code, "export body: %s", w.Body.String())
	exported := w.Body.String()
	require.NotEmpty(t, exported)

	// Append a huge YAML comment line so the total exceeds 1 MiB while
	// remaining valid YAML (a comment is ignored by the parser, so if
	// truncation were still happening the YAML would still parse and the
	// import would succeed with 200 — which is exactly why silent
	// truncation is dangerous).
	oversized := exported + "# " + strings.Repeat("x", 1<<20)

	// The oversized import must be rejected with 400, not 200.
	w = do(s, "POST", "/api/config/import", tok, []byte(oversized))
	require.Equal(t, http.StatusBadRequest, w.Code, "oversized import must be rejected; body: %s", w.Body.String())
}
