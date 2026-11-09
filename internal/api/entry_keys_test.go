package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestEntryKeyEncodedNames(t *testing.T) {
	for _, name := range []string{"office phone", "客户端", "branch/laptop", "literal%2Fname", "name+plus", "client?test#1"} {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.ApplyDefaults()
			live := entry.New(entry.Config{}, nil)
			s := New(store.NewMemStore(), nil, cfg, filepath.Join(t.TempDir(), "config.yaml"), WithKeyManager(live))
			h := s.Router()
			body, err := json.Marshal(entryKeyDTO{Name: name, Key: "test-key-value"})
			require.NoError(t, err)
			created := httptest.NewRecorder()
			h.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "/api/entry/keys", bytes.NewReader(body)))
			require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
			matched, ok := live.ValidateAPIKey("test-key-value")
			require.True(t, ok)
			require.Equal(t, name, matched)
			deleted := httptest.NewRecorder()
			h.ServeHTTP(deleted, httptest.NewRequest(http.MethodDelete, "/api/entry/keys/"+url.PathEscape(name), nil))
			require.Equal(t, http.StatusOK, deleted.Code, deleted.Body.String())
			_, ok = live.ValidateAPIKey("test-key-value")
			require.False(t, ok)
		})
	}
}

func TestEntryKeyRotationAndFailedPersistence(t *testing.T) {
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Entry.APIKeys = []config.APIKeyConfig{{Name: "client", Key: "old-value"}}
	live := entry.New(entry.Config{APIKeys: toEntryAPIKeysProxy(cfg.Entry.APIKeys)}, nil)
	s := New(store.NewMemStore(), nil, cfg, filepath.Join(t.TempDir(), "config.yaml"), WithKeyManager(live))
	h := s.Router()
	rotate := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/entry/keys", bytes.NewBufferString(`{"name":"client","key":"new-value"}`)))
		return w
	}
	w := rotate()
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	_, ok := live.ValidateAPIKey("old-value")
	require.False(t, ok)
	_, ok = live.ValidateAPIKey("new-value")
	require.True(t, ok)
	data, err := os.ReadFile(s.cfgPath)
	require.NoError(t, err)
	require.Contains(t, string(data), "new-value")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/entry/keys", bytes.NewBufferString(`{"name":"client","key":"unintended-value","replace":false}`)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	_, ok = live.ValidateAPIKey("new-value")
	require.True(t, ok)
	_, ok = live.ValidateAPIKey("unintended-value")
	require.False(t, ok)
	s.cfgPath = t.TempDir()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/entry/keys/client", nil))
	require.Equal(t, http.StatusInternalServerError, w.Code)
	_, ok = live.ValidateAPIKey("new-value")
	require.True(t, ok)
	require.Len(t, s.cfg.Entry.APIKeys, 1)
}
