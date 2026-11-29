package api

import (
	"encoding/json"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSourceCatalogUsesAuthenticatedReadAndExistingCreate(t *testing.T) {
	s, _, _, auth := newServer(t)
	require.Equal(t, 401, do(s, "GET", "/api/sources/catalog", "", nil).Code)
	viewer, _ := issueTestSession(t, s, auth, "reader", "viewer")
	require.Equal(t, 200, do(s, "GET", "/api/sources/catalog", viewer, nil).Code)
	require.Equal(t, 403, do(s, "POST", "/api/sources", viewer, []byte(`{"name":"denied","url":"https://example.com/list"}`)).Code)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	w := do(s, "GET", "/api/sources/catalog", token, nil)
	require.Equal(t, 200, w.Code)
	var items []config.CatalogSource
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &items))
	require.Len(t, items, 8)
	for _, item := range items {
		body, err := json.Marshal(map[string]any{"name": item.Name, "url": item.URL, "scheme": item.Scheme, "extractRegex": item.ExtractRegex, "format": "raw", "refreshInterval": "1h", "enabled": true})
		require.NoError(t, err)
		w = do(s, "POST", "/api/sources", token, body)
		require.Equal(t, 201, w.Code, w.Body.String())
		require.Equal(t, 409, do(s, "POST", "/api/sources", token, body).Code)
	}
}
