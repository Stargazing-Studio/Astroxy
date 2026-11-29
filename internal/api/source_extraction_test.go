package api

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSourceExtractionValidationAndRoundTrip(t *testing.T) {
	s, _, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	body := map[string]any{"name": "html", "url": "https://page.example", "format": "raw", "extractRegex": "("}
	encoded, _ := json.Marshal(body)
	w := do(s, "POST", "/api/sources", token, encoded)
	require.Equal(t, 400, w.Code)
	body["extractRegex"] = `proxy="([^"]+)"`
	encoded, _ = json.Marshal(body)
	w = do(s, "POST", "/api/sources", token, encoded)
	require.Equal(t, 201, w.Code, w.Body.String())
	var got sourceDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, body["extractRegex"], got.ExtractRegex)
	w = do(s, "PUT", "/api/sources/"+got.ID, token, []byte(`{"extractRegex":""}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	w = do(s, "GET", "/api/sources", token, nil)
	require.Contains(t, w.Body.String(), `"extractRegex":""`)
}
