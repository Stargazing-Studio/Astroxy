package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
)

func TestListenerProfileConfigPermissionsPersistenceAndRedaction(t *testing.T) {
	s, _, _, auth := newServer(t)
	token, _ := issueTestSession(t, s, auth, "owner", "admin")
	body := []byte(`{"listenerProfiles":[{"name":"us-residential","portStart":12001,"portEnd":12002,"countries":["US"],"apiKeys":[{"name":"crawler","key":"profile-private-secret"}],"minQuality":60,"stickyEnabled":true,"stickyTTLSeconds":600,"dynamicRouting":true,"maxDynamicSessions":20}]}`)
	w := do(s, "PUT", "/api/config", token, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"requiresReload":true`)
	loaded, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Len(t, loaded.Entry.Profiles, 1)
	require.Equal(t, 600, loaded.Entry.Profiles[0].StickyTTLSeconds)
	require.True(t, loaded.Entry.Profiles[0].DynamicRouting)
	require.Equal(t, 20, loaded.Entry.Profiles[0].MaxDynamicSessions)
	w = do(s, "GET", "/api/config/export", token, nil)
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), "profile-private-secret")
	require.Contains(t, w.Body.String(), "<redacted>")
	redacted := append([]byte(nil), w.Body.Bytes()...)
	require.Equal(t, "profile-private-secret", s.cfg.Entry.Profiles[0].APIKeys[0].Key)
	w = do(s, "POST", "/api/config/import", token, redacted)
	require.Equal(t, 400, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "entry.profiles[0].api_keys[0].key")
	w = do(s, "GET", "/api/config/export?include_secrets=true", token, nil)
	require.Contains(t, w.Body.String(), "profile-private-secret")
	operator, _ := issueTestSession(t, s, auth, "operator", "operator")
	w = do(s, "GET", "/api/config", operator, nil)
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), "profile-private-secret")
	w = do(s, "PUT", "/api/config", operator, []byte(`{"systemName":"allowed change"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Len(t, s.cfg.Entry.Profiles, 1)
	w = do(s, "PUT", "/api/config", operator, []byte(`{"listenerProfiles":[]}`))
	require.Equal(t, 403, w.Code, w.Body.String())
	w = do(s, "PUT", "/api/config", token, []byte(`{"listenerProfiles":[{"name":"broken","portStart":0}]}`))
	require.Equal(t, 400, w.Code, w.Body.String())
	require.Equal(t, "us-residential", s.cfg.Entry.Profiles[0].Name)
	w = do(s, "GET", "/api/config", token, nil)
	require.Contains(t, w.Body.String(), `"requiresReload":true`)
	w = do(s, "PUT", "/api/config", token, []byte(`{"listenerProfiles":[]}`))
	require.Equal(t, 200, w.Code)
	require.Empty(t, s.cfg.Entry.Profiles)
	require.Contains(t, w.Body.String(), `"requiresReload":false`)
}

func TestListenerProfileValidation(t *testing.T) {
	p := config.ListenerProfile{Name: "test", PortStart: 12001, PortEnd: 12001, APIKeys: []config.APIKeyConfig{{Name: "client", Key: "secret"}}}
	for name, mutate := range map[string]func(*config.EntryConfig){
		"default conflict": func(c *config.EntryConfig) { c.HTTPPort = 12001 },
		"range conflict": func(c *config.EntryConfig) {
			c.EnableMultiPort = true
			c.PortRangeStart = 12000
			c.PortRangeEnd = 12010
		},
		"profile conflict": func(c *config.EntryConfig) { c.Profiles = append(c.Profiles, p); c.Profiles[1].Name = "other" },
		"duplicate name": func(c *config.EntryConfig) {
			c.Profiles = append(c.Profiles, p)
			c.Profiles[1].PortStart = 12002
			c.Profiles[1].PortEnd = 12002
		},
		"no key":         func(c *config.EntryConfig) { c.Profiles[0].APIKeys = nil },
		"bad country":    func(c *config.EntryConfig) { c.Profiles[0].Countries = []string{"us"} },
		"bad quality":    func(c *config.EntryConfig) { c.Profiles[0].MinQuality = 101 },
		"bad strategy":   func(c *config.EntryConfig) { c.Profiles[0].Strategy = "unsupported" },
		"bad address":    func(c *config.EntryConfig) { c.Profiles[0].BindAddress = "not-an-ip" },
		"bad TTL":        func(c *config.EntryConfig) { c.Profiles[0].StickyEnabled = true },
		"too many ports": func(c *config.EntryConfig) { c.Profiles[0].PortEnd = 12300 },
		"oversized key":  func(c *config.EntryConfig) { c.Profiles[0].APIKeys[0].Key = strings.Repeat("x", 256) },
	} {
		t.Run(name, func(t *testing.T) {
			c := config.EntryConfig{Profiles: config.CloneListenerProfiles([]config.ListenerProfile{p})}
			mutate(&c)
			require.Error(t, c.ValidateProfiles())
		})
	}
	c := config.EntryConfig{Profiles: []config.ListenerProfile{p}}
	require.NoError(t, c.ValidateProfiles())
	copy := config.ToSettings(&config.Config{Entry: c})
	require.NoError(t, json.Unmarshal([]byte(`{"listenerProfiles":[{"name":"changed","apiKeys":[{"key":"changed"}]}]}`), &copy))
	require.Equal(t, "test", c.Profiles[0].Name)
	require.Equal(t, "secret", c.Profiles[0].APIKeys[0].Key)
}
