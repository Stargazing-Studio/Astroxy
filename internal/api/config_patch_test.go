package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
)

func TestSettingsExplicitZeroAndEmptyDifferFromOmittedFields(t *testing.T) {
	s, _, _, auth := newServer(t, func(c *config.Config) {
		c.Auth.SubToken = "existing-token"
		c.Scheduler.NodeTTLS = 3600
	})
	s.SetSubToken(s.cfg.Auth.SubToken)
	s.onSave = func(c *config.Config) error { s.SetSubToken(c.Auth.SubToken); return nil }
	token, _ := issueTestSession(t, s, auth, "admin", "admin")
	w := do(s, "PUT", "/api/config", token, []byte(`{"systemName":"renamed"}`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "existing-token", s.cfg.Auth.SubToken)
	assert.Equal(t, 3600, s.cfg.Scheduler.NodeTTLS)
	w = do(s, "PUT", "/api/config", token, []byte(`{"subToken":"","nodeTTL":0}`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, s.cfg.Auth.SubToken)
	assert.Zero(t, s.cfg.Scheduler.NodeTTLS)
	saved, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	assert.Empty(t, saved.Auth.SubToken)
	assert.Zero(t, saved.Scheduler.NodeTTLS)
	w = do(s, "GET", "/api/sub?token=existing-token", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestSettingsOperatorCannotRotateOrClearSubscriptionToken(t *testing.T) {
	s, _, _, auth := newServer(t, func(c *config.Config) { c.Auth.SubToken = "existing-token" })
	token, _ := issueTestSession(t, s, auth, "operator", "operator")
	for _, body := range []string{`{"subToken":""}`, `{"subToken":"replacement"}`} {
		w := do(s, "PUT", "/api/config", token, []byte(body))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "existing-token", s.cfg.Auth.SubToken)
	}
}

func TestInvalidSettingsDurationsNeverReachPersistenceOrLiveApply(t *testing.T) {
	s, _, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "admin", "admin")
	applied := false
	s.onSave = func(*config.Config) error { applied = true; return nil }
	for _, body := range []string{
		`{"healthCheckTimeout":10000000000}`,
		`{"healthCheckInterval":10000000000}`,
		`{"refreshInterval":3000000}`,
		`{"nodeTTL":10000000000}`,
		`{"nodeTTL":-1}`,
		`{"reaperInterval":10000000000}`,
	} {
		w := do(s, "PUT", "/api/config", token, []byte(body))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	}
	assert.False(t, applied)
	_, err := os.Stat(s.cfgPath)
	assert.True(t, os.IsNotExist(err))
}

type failingRequestBody struct {
	io.Reader
	err error
}

func (b failingRequestBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		return n, b.err
	}
	return n, err
}

func TestIncompleteConfigUploadDoesNotReplaceConfiguration(t *testing.T) {
	s, _, _, _ := newServer(t)
	before := *s.cfg
	require.NoError(t, os.WriteFile(s.cfgPath, []byte("original config"), 0600))
	for _, path := range []string{"/api/config", "/api/config/import"} {
		body := "system_name: partial"
		if path == "/api/config" {
			body = `{"systemName":"partial"}`
		}
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.Body = io.NopCloser(failingRequestBody{strings.NewReader(body), errors.New("connection reset during upload")})
		w := httptest.NewRecorder()
		if path == "/api/config" {
			s.handlePutConfig(w, r)
		} else {
			s.handleConfigImport(w, r)
		}
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Equal(t, before, *s.cfg)
		saved, err := os.ReadFile(s.cfgPath)
		require.NoError(t, err)
		assert.Equal(t, "original config", string(saved))
	}
}
