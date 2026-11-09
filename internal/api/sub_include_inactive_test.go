package api

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestSubIncludeInactiveLooseBool verifies include_inactive is parsed with the
// shared loose parseBool helper (like enabled/alive), so 1/TRUE/on all opt in
// rather than only the literal "true". Absent still means excluded.
func TestSubIncludeInactiveLooseBool(t *testing.T) {
	s, st, _, _ := newServer(t)
	for _, state := range []model.NodeStatus{model.StatusDisabled, model.StatusBlacklisted} {
		p := model.Proxy{ID: string(state), Name: string(state), Host: "192.0.2.1", Port: 8080, Scheme: "http", Alive: true, LastCheck: time.Now(), Enabled: state != model.StatusDisabled, Status: state}
		require.NoError(t, st.Save(context.Background(), p))
	}

	w := do(s, "GET", "/api/sub?format=plain&include_inactive=1&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 2, "include_inactive=1 must behave like true")

	w = do(s, "GET", "/api/sub?format=plain&include_inactive=TRUE&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 2, "include_inactive=TRUE must behave like true")

	w = do(s, "GET", "/api/sub?format=plain&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Empty(t, nonEmptyLines(w.Body.String()), "absent include_inactive still excludes lifecycle nodes")
}
