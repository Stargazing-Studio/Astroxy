package api

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestPlaygroundPermissionsInputAndConcurrency(t *testing.T) {
	s, st, _, auth := newServer(t)
	admin, _ := issueTestSession(t, s, auth, "owner", "admin")
	viewer, _ := issueTestSession(t, s, auth, "reader", "viewer")
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "node", Host: "127.0.0.1", Port: 1, Scheme: "http"}))
	body := []byte(`{"url":"http://127.0.0.1/","method":"GET"}`)
	require.Equal(t, 403, do(s, "POST", "/api/nodes/node/request", viewer, body).Code)
	require.Equal(t, 400, do(s, "POST", "/api/nodes/node/request", admin, []byte(`{"url":"https://example.test","method":"POST"}`)).Code)
	for i := 0; i < 4; i++ {
		s.playgroundSlots <- struct{}{}
	}
	require.Equal(t, 429, do(s, "POST", "/api/nodes/node/request", admin, body).Code)
	for i := 0; i < 4; i++ {
		<-s.playgroundSlots
	}
	w := do(s, "POST", "/api/nodes/node/request", admin, body)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "not permitted")
	p, err := st.Get(context.Background(), "node")
	require.NoError(t, err)
	require.True(t, p.LastCheck.IsZero())
	require.Zero(t, p.FailureCount)
}
