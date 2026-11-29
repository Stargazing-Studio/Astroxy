package api

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestFreeTextPreviewAndConfirmationDedup(t *testing.T) {
	s, _, _, _ := newServer(t)
	token := loginOK(t, s)
	body := []byte(`{"content":"广告 192.0.2.1:8080 192.0.2.1:8080 socks5://u:private@192.0.2.2:1080","format":"free-text","bareScheme":"socks5"}`)
	w := do(s, "POST", "/api/import/parse", token, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "private")
	var preview struct {
		Valid, Duplicate, Existing int
		Preview                    []struct {
			Scheme   string
			Existing bool
		}
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &preview))
	require.Equal(t, 2, preview.Valid)
	require.Equal(t, 1, preview.Duplicate)
	require.Len(t, preview.Preview, 2)
	require.Equal(t, "socks5", preview.Preview[0].Scheme)
	w = do(s, "POST", "/api/import", token, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"imported":2`)
	w = do(s, "POST", "/api/import/parse", token, body)
	require.Equal(t, 200, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &preview))
	require.Equal(t, 2, preview.Existing)
	w = do(s, "POST", "/api/import", token, body)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"imported":0`)
	require.Contains(t, w.Body.String(), `"existing":2`)
	big, _ := json.Marshal(map[string]string{"content": strings.Repeat("a", (2<<20)+1), "format": "free-text"})
	w = do(s, "POST", "/api/import", token, big)
	require.Equal(t, 413, w.Code)
	w = do(s, "POST", "/api/import/parse", token, []byte(`{"content":"192.0.2.1:80","bareScheme":"ftp"}`))
	require.Equal(t, 400, w.Code)
}
