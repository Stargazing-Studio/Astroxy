package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
	"github.com/stretchr/testify/require"
)

func TestManagedClientSecretsAndPolicySurviveRename(t *testing.T) {
	s, _, _, _ := newServer(t)
	svc := entry.New(entry.Config{}, nil)
	s.entry = svc
	s.keyManager = svc
	admin := loginOK(t, s)
	w := do(s, "POST", "/api/entry/clients", admin, []byte(`{"name":"Crawler","policy":{"selection":{"version":1,"countries":["JP"]},"maxConnections":1,"operations":["entry","sessions"]}}`))
	require.Equal(t, 201, w.Code, w.Body.String())
	var created struct {
		Client clientDTO `json:"client"`
		Key    string    `json:"key"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Len(t, created.Key, 43)
	contents, err := os.ReadFile(s.cfgPath)
	require.NoError(t, err)
	require.NotContains(t, string(contents), created.Key)
	w = do(s, "GET", "/api/entry/clients", admin)
	require.NotContains(t, w.Body.String(), created.Key)
	require.Contains(t, w.Body.String(), created.Client.Fingerprint)
	require.True(t, svc.ClientPermission(created.Key, "", "entry"))
	require.False(t, svc.ClientPermission(created.Key, "", "distribute"))
	w = do(s, "PUT", "/api/entry/clients/"+created.Client.ID, admin, []byte(`{"name":"Renamed","policy":{"selection":{"version":1,"countries":["JP"]},"maxConnections":1,"operations":["entry","sessions"]}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), created.Client.ID)
	w = do(s, "POST", "/api/entry/clients/"+created.Client.ID+"/rotate-key", admin)
	require.Equal(t, 200, w.Code)
	_, _, ok := svc.ClientIdentity(created.Key, "")
	require.False(t, ok)
}

func TestManagedProfileClientIsolationAndRename(t *testing.T) {
	s, _, _, _ := newServer(t, func(c *config.Config) {
		c.Entry.Profiles = []config.ListenerProfile{{Name: "Tokyo", PortStart: 12001, PortEnd: 12001, APIKeys: []config.APIKeyConfig{{Name: "legacy", Key: "initial-secret"}}}}
	})
	s.cfg.EnsureClientIDs()
	profile := s.cfg.Entry.Profiles[0].ID
	svc := entry.New(entry.Config{Profiles: s.cfg.Entry.Profiles}, nil)
	s.entry = svc
	s.keyManager = svc
	admin := loginOK(t, s)
	w := do(s, "POST", "/api/entry/clients?profile="+profile, admin, []byte(`{"name":"Crawler","policy":{"selection":{"version":1},"maxConnections":2,"operations":["entry","distribute","sessions"]}}`))
	require.Equal(t, 201, w.Code, w.Body.String())
	var created struct {
		Client clientDTO
		Key    string
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.True(t, svc.ClientPermission(created.Key, profile, "entry"))
	require.False(t, svc.ClientPermission(created.Key, "", "entry"))
	ledger := &usage.Ledger{Store: s.store}
	reservation := ledger.Open(created.Client.ID, created.Client.Policy)
	n, err := reservation.Take(context.Background(), 21)
	require.NoError(t, err)
	reservation.Record(n, n, true)
	require.NoError(t, reservation.Close(context.Background()))
	w = do(s, "GET", "/api/entry/clients/"+created.Client.ID+"/usage?profile="+profile, admin)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"upload":21`)
	w = do(s, "GET", "/api/entry/clients/"+created.Client.ID+"/usage", admin)
	require.Equal(t, 404, w.Code)
	stale := config.CloneListenerProfiles(s.cfg.Entry.Profiles)
	stale[0].Name = "Japan renamed"
	for i := range stale[0].APIKeys {
		if stale[0].APIKeys[i].ID == created.Client.ID {
			stale[0].APIKeys[i].Policy = nil
		}
	}
	w = do(s, "POST", "/api/entry/clients/"+created.Client.ID+"/rotate-key?profile="+profile, admin)
	require.Equal(t, 200, w.Code)
	var rotated struct{ Key string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rotated))
	body, err := json.Marshal(map[string]any{"listenerProfiles": stale})
	require.NoError(t, err)
	w = do(s, "PUT", "/api/config", admin, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	loaded, err := config.Load(s.cfgPath)
	require.NoError(t, err)
	require.Equal(t, profile, loaded.Entry.Profiles[0].ID)
	restarted := entry.New(entry.Config{Profiles: loaded.Entry.Profiles}, nil)
	require.True(t, restarted.ClientPermission(rotated.Key, profile, "entry"))
	require.False(t, restarted.ClientPermission(created.Key, profile, "entry"))
	for _, k := range loaded.Entry.Profiles[0].APIKeys {
		if k.ID == created.Client.ID {
			require.NotNil(t, k.Policy)
			require.Equal(t, 2, k.Policy.MaxConnections)
		}
	}
	request := httptest.NewRequest("GET", "/api/entry-sub?profile="+profile+"&key="+rotated.Key+"&entry=socks5://127.0.0.1:12001&format=plain", nil)
	w = httptest.NewRecorder()
	s.handleEntrySubscription(w, request)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Header().Get("Subscription-Userinfo"), "upload=21")
}

func TestProfileClientDistributionKeepsListenerScope(t *testing.T) {
	s, _, _, _ := newServer(t, func(c *config.Config) {
		c.Entry.Profiles = []config.ListenerProfile{{Name: "Tokyo", PortStart: 12001, PortEnd: 12001, Countries: []string{"JP"}, APIKeys: []config.APIKeyConfig{{Name: "regional", Key: "regional-secret"}}}}
	})
	s.cfg.EnsureClientIDs()
	p := s.cfg.Entry.Profiles[0]
	s.entry = entry.New(entry.Config{Profiles: s.cfg.Entry.Profiles}, nil)
	r := httptest.NewRequest("GET", "/api/distribute?profile="+p.ID, nil)
	r.Header.Set("X-API-Key", "regional-secret")
	filtered, err := s.clientCandidates(r, []model.Proxy{{ID: "jp", Country: "JP"}, {ID: "us", Country: "US"}})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	require.Equal(t, "jp", filtered[0].ID)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	require.NotEqual(t, 401, w.Code)
	require.NotEqual(t, 403, w.Code)
	r = httptest.NewRequest("GET", "/api/distribute?profile=other", nil)
	r.Header.Set("X-API-Key", "regional-secret")
	w = httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	require.Equal(t, 401, w.Code)
}
