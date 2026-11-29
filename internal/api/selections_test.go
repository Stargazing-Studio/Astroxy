package api

import (
	"context"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestSelectionsApplyToListsSubscriptionsAndDistribution(t *testing.T) {
	s, st, _, auth := newServer(t)
	token := loginOK(t, s)
	ctx := context.Background()
	for _, p := range []model.Proxy{{ID: "jp", Country: "JP", Host: "jp.example", EgressIP: "8.8.8.8", ASN: 15169}, {ID: "us", Country: "US", Host: "us.example", EgressIP: "8.8.8.9", ASN: 15169}, {ID: "unknown", Country: "JP", Host: "unknown.example"}} {
		p.Scheme = "http"
		p.Port = 80
		p.Alive = true
		p.Enabled = true
		p.LastCheck = time.Now()
		require.NoError(t, st.Save(ctx, p))
	}
	w := do(s, "POST", "/api/selections", token, []byte(`{"name":"JP","kind":"group","spec":{"version":1,"countries":["JP"]}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var rec selection.Record
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rec))
	for _, path := range []string{"/api/nodes?selection_id=", "/api/distribute?format=json&count=50&selection_id=", "/api/sub?format=plain&token=" + testSubToken + "&selection_id="} {
		w = do(s, "GET", path+rec.ID, token)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "jp.example")
		require.NotContains(t, w.Body.String(), "us.example")
	}
	w = do(s, "GET", "/api/nodes/aggregate?by=network", token)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "8.8.8.0/24")
	require.Contains(t, w.Body.String(), `"uniqueExits":2`)
	require.Contains(t, w.Body.String(), `"key":"unknown"`)
	op, _ := issueTestSession(t, s, auth, "operator", "operator")
	w = do(s, "POST", "/api/selections", op, []byte(`{"name":"denied","kind":"group","spec":{"version":1}}`))
	require.Equal(t, 403, w.Code)
	viewer, _ := issueTestSession(t, s, auth, "viewer", "viewer")
	w = do(s, "POST", "/api/selections", viewer, []byte(`{"name":"mine","kind":"view","spec":{"version":1}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var view selection.Record
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	w = do(s, "GET", "/api/nodes?selection_id="+view.ID, op)
	require.Equal(t, 403, w.Code)
	w = do(s, "GET", "/api/sub?token="+testSubToken+"&selection_id="+view.ID, "")
	require.Equal(t, 403, w.Code)
	w = do(s, "PUT", "/api/selections/"+rec.ID, token, []byte(`{"name":"JP edit","kind":"group","version":0,"spec":{"version":1}}`))
	require.Equal(t, 409, w.Code)
}
