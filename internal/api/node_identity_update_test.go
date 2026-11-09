package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// TestNodeSchemeOnlyPatchMigratesIdentity keeps the primary key in sync with the scheme.
func TestNodeSchemeOnlyPatchMigratesIdentity(t *testing.T) {
	s, st, _, _ := newServer(t)
	tok := loginOK(t, s)

	create := `{"name":"idm","protocol":"socks5","host":"192.0.2.77","port":1080,"username":"u","password":"p"}`
	w := do(s, "POST", "/api/nodes", tok, []byte(create))
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	var first nodeDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &first))

	w = do(s, "PUT", "/api/nodes/"+first.ID, tok, []byte(`{"protocol":"http"}`))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var updated nodeDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.NotEqual(t, first.ID, updated.ID, "scheme-only edit must migrate the primary key")

	stored, err := st.Get(context.Background(), updated.ID)
	require.NoError(t, err)
	assert.Equal(t, model.ProxyIdentity(stored), stored.ID, "stored key must equal model.ProxyIdentity")

	_, err = st.Get(context.Background(), first.ID)
	assert.ErrorIs(t, err, store.ErrNotFound, "stale pre-migration row must be gone")

	// Re-creating the same config must preserve the migrated row.
	w = do(s, "POST", "/api/nodes", tok, []byte(`{"name":"idm-2","protocol":"http","host":"192.0.2.77","port":1080,"username":"u","password":"p"}`))
	require.Equal(t, http.StatusConflict, w.Code, "body: %s", w.Body.String())

	all, err := st.List(context.Background(), store.Filter{})
	require.NoError(t, err)
	rows := 0
	for _, p := range all {
		if p.Host == "192.0.2.77" && p.Port == 1080 {
			rows++
		}
	}
	assert.Equal(t, 1, rows, "re-creating a config-identical node must not duplicate the row")
}
