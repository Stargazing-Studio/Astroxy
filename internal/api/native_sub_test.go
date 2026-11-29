package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestNativeExportsAndTemplatePermissions(t *testing.T) {
	s, st, _, auth := newServer(t)
	admin, _ := issueTestSession(t, s, auth, "owner", "admin")
	op, _ := issueTestSession(t, s, auth, "operator", "operator")
	body := []byte(`{"subscriptionTemplates":{"singBox":"{\"route\":{\"rules\":[{\"domain_suffix\":[\"internal.example\"],\"action\":\"route\",\"outbound\":\"DIRECT\"}]}}","mihomo":"rules:\n - DOMAIN-SUFFIX,internal.example,DIRECT\n - MATCH,ASTROXY\n"}}`)
	require.Equal(t, 403, do(s, "PUT", "/api/config", op, body).Code)
	w := do(s, "PUT", "/api/config", admin, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	cfg, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Contains(t, cfg.SubscriptionTemplates.SingBox, "internal.example")
	w = do(s, "GET", "/api/config", op)
	require.NotContains(t, w.Body.String(), "internal.example")
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "node", Host: "example.com", Port: 443, Scheme: "vless", Password: "bf000d23-0752-40b4-affe-68f7707a9661", Alive: true, Enabled: true, LastCheck: time.Now()}))
	for _, format := range []string{"sing-box", "mihomo"} {
		for _, path := range []string{"/api/sub?token=" + testSubToken + "&format=", "/api/distribute?format="} {
			w = do(s, "GET", path+format, admin)
			require.Equal(t, 200, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "internal.example")
			require.Contains(t, w.Body.String(), "example.com")
			require.Contains(t, w.Header().Get("X-Astroxy-Client-Version"), format+"/")
		}
	}
	bad, _ := json.Marshal(map[string]any{"subscriptionTemplates": map[string]any{"singBox": `{"outbounds":[]}`}})
	require.Equal(t, 400, do(s, "PUT", "/api/config", admin, bad).Code)
	require.Contains(t, s.cfg.SubscriptionTemplates.SingBox, "internal.example")
}
