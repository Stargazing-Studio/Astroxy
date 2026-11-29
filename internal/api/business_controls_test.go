package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestClientFeedbackAuthenticationAndReceiptScope(t *testing.T) {
	s, st, _, a := newServer(t)
	svc := entry.New(entry.Config{APIKeys: []entry.APIKey{{ID: "a", Name: "alice", Key: "alice-key"}, {ID: "b", Name: "bob", Key: "bob-key"}}}, nil)
	s.entry = svc
	s.keyManager = svc
	request := func(method, path, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("X-API-Key", key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "p", Host: "p.example", Port: 80, Scheme: "http", Enabled: true, Alive: true, LastCheck: time.Now()}))
	w := request("GET", "/api/distribute?target=a.com", "alice-key", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var output distributeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &output))
	require.NotEmpty(t, output.Receipts["p"])
	body, _ := json.Marshal(entry.FeedbackInput{Receipt: output.Receipts["p"], NodeID: "p", Target: "a.com", CooldownSeconds: 60})
	require.Equal(t, 403, request("POST", "/api/feedback", "bob-key", string(body)).Code)
	require.Equal(t, 204, request("POST", "/api/feedback?clientId=b", "alice-key", string(body)).Code)
	w = request("GET", "/api/client/receipts?clientId=a", "bob-key", "")
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), output.Receipts["p"])
	require.False(t, businessKeyPath("POST", "/api/sessions/x/rotate/extra"))
	require.Equal(t, 401, request("GET", "/api/sessions", "invalid", "").Code)
	require.Equal(t, 403, request("GET", "/api/entry/keys", "alice-key", "").Code)
	require.Equal(t, 404, request("GET", "/api/sessions/x/rotate/extra", "alice-key", "").Code)
	require.Equal(t, 409, request("POST", "/api/sessions/missing/rotate", "alice-key", `{"idempotencyKey":"first"}`).Code)
	viewer, _ := issueTestSession(t, s, a, "view-feedback", "viewer")
	require.Equal(t, 403, do(s, "POST", "/api/feedback?clientId=a", viewer, body).Code)
	for range 59 {
		require.Equal(t, 204, request("POST", "/api/feedback", "alice-key", string(body)).Code)
	}
	require.Equal(t, 429, request("POST", "/api/feedback", "alice-key", string(body)).Code)
}
