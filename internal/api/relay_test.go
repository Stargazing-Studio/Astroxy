package api

import (
	"context"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestRelayUpdateMigratesIdentityAndClearsOldHealth(t *testing.T) {
	s, st, _, _ := newServer(t)
	token := loginOK(t, s)
	ctx := context.Background()
	exit := model.Proxy{ID: "exit", Name: "exit", Host: "exit.example", Port: 8080, Scheme: "http", Enabled: true, Alive: true, LastCheck: time.Now(), HealthExpiresAt: time.Now().Add(time.Hour)}
	relay := model.Proxy{ID: "relay", Name: "first", Host: "first.example", Port: 1080, Scheme: "socks5", Enabled: true}
	require.NoError(t, st.Save(ctx, exit))
	require.NoError(t, st.Save(ctx, relay))
	w := do(s, "PUT", "/api/nodes/exit", token, []byte(`{"relayIds":["relay"]}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var result nodeDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.NotEqual(t, "exit", result.ID)
	require.Equal(t, []string{"first"}, result.RelayPath)
	got, err := st.Get(ctx, result.ID)
	require.NoError(t, err)
	require.False(t, got.Alive)
	require.True(t, got.LastCheck.IsZero())
	require.Len(t, got.Relays, 1)
	relay.Host = "edited.example"
	require.NoError(t, st.Save(ctx, relay))
	got, err = st.Get(ctx, result.ID)
	require.NoError(t, err)
	require.Equal(t, "first.example", got.Relays[0].Host)
	w = do(s, "PUT", "/api/nodes/"+result.ID, token, []byte(`{"relayIds":["relay","relay"]}`))
	require.Equal(t, 400, w.Code)
	w = do(s, "PUT", "/api/nodes/"+result.ID, token, []byte(`{"relayIds":[]}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	got, err = st.Get(ctx, result.ID)
	require.NoError(t, err)
	require.Empty(t, got.Relays)
}
