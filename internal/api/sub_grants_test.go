package api

import (
	"context"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/subgrant"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestGrantSubscriptionEnforcesScopeAndRecordsDownloads(t *testing.T) {
	s, st, _, auth := newServer(t)
	admin := loginOK(t, s)
	for _, p := range []model.Proxy{{ID: "jp", Host: "jp.example", Country: "JP"}, {ID: "us", Host: "us.example", Country: "US"}} {
		p.Port = 80
		p.Scheme = "http"
		p.Enabled = true
		p.Alive = true
		p.LastCheck = time.Now()
		require.NoError(t, st.Save(context.Background(), p))
	}
	w := do(s, "POST", "/api/subscription-grants", admin, []byte(`{"name":"Japan Team","format":"plain","limit":1,"updateHours":6,"spec":{"version":1,"countries":["JP"]}}`))
	require.Equal(t, 201, w.Code, w.Body.String())
	var created struct {
		Grant subgrant.Grant `json:"grant"`
		Token string         `json:"token"`
		Path  string         `json:"path"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.Token)
	s.SetSubToken("")
	w = do(s, "GET", created.Path+"&country=US&limit=100&format=json&alive=false", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "jp.example")
	require.NotContains(t, w.Body.String(), "us.example")
	require.Equal(t, "6", w.Header().Get("Profile-Update-Interval"))
	require.Empty(t, w.Header().Get("Subscription-Userinfo"))
	w = do(s, "GET", "/api/subscription-grants/"+created.Grant.ID+"/audit", admin)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"nodes":1`)
	w = do(s, "GET", "/api/subscription-grants", admin)
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), created.Token)
	require.NotContains(t, w.Body.String(), "token_hash")
	op, _ := issueTestSession(t, s, auth, "operator", "operator")
	require.Equal(t, 403, do(s, "GET", "/api/subscription-grants", op).Code)
	w = do(s, "DELETE", "/api/subscription-grants/"+created.Grant.ID+"?version=1", admin)
	require.Equal(t, 204, w.Code)
	require.Equal(t, 401, do(s, "GET", created.Path, "").Code)
}
