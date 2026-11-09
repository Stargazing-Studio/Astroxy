package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestSourceProxySchemeTimeoutRoundTrip verifies that a source's per-source
// proxy scheme and fetch timeout survive the full API round trip: POST body ->
// store record (what source.ConfigFromStoreSources reads) -> response DTO ->
// GET list -> partial PUT. Without this an API-created source could only get
// adapter defaults, so a SOCKS list's nodes would be mislabeled http.
func TestSourceProxySchemeTimeoutRoundTrip(t *testing.T) {
	s, st, _, _ := newServer(t)
	tok := loginOK(t, s)

	body := `{"name":"socks-list","url":"https://example.com/socks.txt","type":"list","scheme":"SOCKS5","timeout_s":42}`
	w := do(s, "POST", "/api/sources", tok, []byte(body))
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	var created sourceDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, model.SchemeSocks5, created.Scheme, "scheme is normalized to lower case")
	assert.Equal(t, 42, created.TimeoutS)

	// Persisted through to the store record the source manager rebuilds from.
	rec, err := st.GetSource(context.Background(), created.ID)
	require.NoError(t, err)
	assert.Equal(t, model.SchemeSocks5, rec.Scheme)
	assert.Equal(t, 42, rec.TimeoutS)

	// GET round-trips the same values.
	w = do(s, "GET", "/api/sources", tok)
	require.Equal(t, http.StatusOK, w.Code)
	var list []sourceDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&list))
	require.Len(t, list, 1)
	assert.Equal(t, model.SchemeSocks5, list[0].Scheme)
	assert.Equal(t, 42, list[0].TimeoutS)

	// A partial update can retarget both fields.
	w = do(s, "PUT", "/api/sources/"+created.ID, tok, []byte(`{"scheme":"socks4","timeout_s":7}`))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var updated sourceDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	require.NotEmpty(t, updated.ID, "the upsert must re-save under the same derived ID")
	assert.Equal(t, model.SchemeSocks4, updated.Scheme)
	assert.Equal(t, 7, updated.TimeoutS)
}

// TestSourceCreateRejectsUnknownProxyScheme verifies the create path rejects a
// typo'd proxy scheme instead of persisting it (which would silently mislabel
// every type-less node from the source).
func TestSourceCreateRejectsUnknownProxyScheme(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)
	w := do(s, "POST", "/api/sources", tok,
		[]byte(`{"name":"bad","url":"https://example.com/x.txt","scheme":"sock5"}`))
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
}
