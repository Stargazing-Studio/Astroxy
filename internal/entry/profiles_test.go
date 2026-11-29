package entry

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"github.com/stretchr/testify/require"
)

func testProfile(name string, port int, country string) config.ListenerProfile {
	return config.ListenerProfile{Name: name, PortStart: port, PortEnd: port, Countries: []string{country}, APIKeys: []config.APIKeyConfig{{Name: "client", Key: name + "-secret"}}}
}

func TestScenarioProfileFilteringCoversPinnedAndSelectedNodes(t *testing.T) {
	plan := model.ScenarioTemplate{Name: "business", URL: "https://app.example", Kind: "http", TimeoutSeconds: 1, TTLSeconds: 60}
	p := model.Proxy{ID: "app", Scenarios: []model.ScenarioResult{{Template: plan, State: "success", ExpiresAt: time.Now().Add(time.Minute)}}}
	source := profileSource{source: &stubSource{nodes: []model.Proxy{p}, byID: map[string]model.Proxy{"app": p}}, profile: config.ListenerProfile{Tags: []string{"scenario:business"}}, plans: func() []model.ScenarioTemplate { return []model.ScenarioTemplate{plan} }}
	ps, err := source.HealthyNodes(context.Background())
	require.NoError(t, err)
	require.Len(t, ps, 1)
	_, err = source.NodeByID(context.Background(), "app")
	require.NoError(t, err)
	plan.SuccessText = "new condition"
	ps, err = source.HealthyNodes(context.Background())
	require.NoError(t, err)
	require.Empty(t, ps)
	_, err = source.NodeByID(context.Background(), "app")
	require.ErrorIs(t, err, ErrNoHealthy)
}

func TestProfilesProtocolIsolationAndLifecycle(t *testing.T) {
	port := freePortRange(t, 3)
	cfg := Config{HTTPPort: port, AllowPrivateTargets: true, AuthToken: "root-secret", Profiles: []config.ListenerProfile{testProfile("us", port+1, "US"), testProfile("jp", port+2, "JP")}}
	svc := New(cfg, &stubSource{nodes: []model.Proxy{{ID: "us-node", Country: "US"}, {ID: "jp-node", Country: "JP"}}}, WithForwarder(multiPortEcho{}))
	require.NoError(t, svc.Start(context.Background()))
	t.Cleanup(svc.Stop)
	require.False(t, svc.Disabled())
	require.Len(t, svc.ListenerStatus().Profiles, 2)
	_, ok := svc.ValidateAPIKey("us-secret")
	require.False(t, ok)
	for i, name := range []string{"us", "jp"} {
		for _, scheme := range []string{model.SchemeHTTP, model.SchemeSocks5} {
			t.Run(name+"/"+scheme, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				p := model.Proxy{Scheme: scheme, Host: "127.0.0.1", Port: port + i + 1, Username: "client", Password: "root-secret"}
				conn, err := proxydial.DialContext(ctx, p, "example.com:443")
				if conn != nil {
					conn.Close()
				}
				require.Error(t, err)
				p.Password = name + "-secret"
				conn, err = proxydial.DialContext(ctx, p, "example.com:443")
				require.NoError(t, err)
				defer conn.Close()
				require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
				line, err := bufio.NewReader(conn).ReadString('\n')
				require.NoError(t, err)
				require.Equal(t, name+"-node\n", line)
				require.Greater(t, svc.ActiveNodeConnections(name+"-node"), 0)
			})
		}
	}
	cfg.Profiles[0].Countries = []string{"DE"}
	cfg.Profiles[0].APIKeys[0].Key = "replacement"
	svc.UpdateConfig(cfg)
	require.Equal(t, []string{"US"}, svc.profiles[0].source.(profileSource).profile.Countries)
	_, ok = svc.profiles[0].checkAuth("us-secret")
	require.True(t, ok, "profiles stay unchanged until restart")
	svc.Stop()
	for p := port; p <= port+2; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		require.NoError(t, err)
		ln.Close()
	}
}

func TestProfileFiltersApplyToPinnedAndRetrySelections(t *testing.T) {
	p := testProfile("us", 10001, "US")
	p.MinQuality = 60
	p.QualityTypes = []string{"residential"}
	p.Tags = []string{"stable"}
	good := model.Proxy{ID: "good", Country: "US", IPQualityScore: 80, IPQualityStatus: "evaluated", IPQualityType: "residential", Tags: []string{"stable"}}
	bad := good
	bad.ID = "foreign"
	bad.Country = "JP"
	p.Rules = []config.RuleConfig{{Match: "*", Action: "proxy", Target: bad.ID}}
	source := &stubSource{nodes: []model.Proxy{bad, good}, byID: map[string]model.Proxy{bad.ID: bad}}
	svc := New(Config{Profiles: []config.ListenerProfile{p}}, source)
	child := svc.profiles[0]
	chosen, ok := child.selectConnectionNode(context.Background(), "example.com:443", "client")
	require.True(t, ok)
	require.Equal(t, "good", chosen.ID)
	chosen, ok = child.selectRetryNode(context.Background(), "example.com:443", "client", map[string]struct{}{}, bad)
	require.True(t, ok)
	require.Equal(t, "good", chosen.ID)
	source.mu.Lock()
	source.nodes = []model.Proxy{bad}
	source.mu.Unlock()
	_, ok = child.selectConnectionNode(context.Background(), "example.com:443", "client")
	require.False(t, ok)
	_, ok = child.selectRetryNode(context.Background(), "example.com:443", "client", map[string]struct{}{}, good)
	require.False(t, ok)
	for _, mutate := range []func(*model.Proxy){func(n *model.Proxy) { n.Tags = nil }, func(n *model.Proxy) { n.IPQualityScore = 20 }, func(n *model.Proxy) { n.IPQualityType = "datacenter" }, func(n *model.Proxy) { n.IPQualityStatus = "database_unavailable" }} {
		node := good
		mutate(&node)
		require.False(t, p.Matches(node))
	}
}

func TestProfileConflictRollsBackDefaultAndEarlierProfiles(t *testing.T) {
	port := freePortRange(t, 3)
	busy, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port+2))
	require.NoError(t, err)
	defer busy.Close()
	svc := New(Config{HTTPPort: port, Profiles: []config.ListenerProfile{testProfile("first", port+1, "US"), testProfile("second", port+2, "JP")}}, &stubSource{})
	t.Cleanup(svc.Stop)
	require.Error(t, svc.Start(context.Background()))
	h, s := svc.Active()
	require.False(t, h || s)
	for p := port; p < port+2; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		require.NoError(t, err)
		ln.Close()
	}
	busy.Close()
	require.NoError(t, svc.Start(context.Background()))
	silent, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port+1))
	require.NoError(t, err)
	defer silent.Close()
	svc.Stop()
	silent.SetReadDeadline(time.Now().Add(time.Second))
	_, err = silent.Read(make([]byte, 1))
	require.Error(t, err)
	if e, ok := err.(net.Error); ok {
		require.False(t, e.Timeout())
	}
}

func TestProfileStickyNamespacesSurviveRestart(t *testing.T) {
	store, err := sticky.OpenBoltLeaseStore(filepath.Join(t.TempDir(), "leases.db"))
	require.NoError(t, err)
	defer store.Close()
	profiles := []config.ListenerProfile{testProfile("one", 10001, "US"), testProfile("two", 10002, "JP")}
	for i := range profiles {
		profiles[i].StickyEnabled = true
		profiles[i].StickyTTLSeconds = 600
	}
	cfg := Config{Profiles: profiles}
	source := &stubSource{nodes: []model.Proxy{{ID: "us", Country: "US", EgressIP: "1.1.1.1"}, {ID: "jp", Country: "JP", EgressIP: "2.2.2.2"}}}
	svc := New(cfg, source, WithLeaseStore(store))
	for _, child := range svc.profiles {
		_, ok := child.selectConnectionNode(context.Background(), "example.com:443", "same-account")
		require.True(t, ok)
	}
	require.EqualValues(t, 1, svc.LeaseLoadStats().Count("1.1.1.1"))
	require.EqualValues(t, 1, svc.LeaseLoadStats().Count("2.2.2.2"))
	require.NoError(t, svc.PersistLeases(context.Background()))
	root, err := store.LoadLeases(context.Background())
	require.NoError(t, err)
	require.Empty(t, root)
	svc = New(cfg, source, WithLeaseStore(store))
	require.NoError(t, svc.RestoreLeases(context.Background()))
	require.EqualValues(t, 1, svc.LeaseLoadStats().Count("1.1.1.1"))
	require.EqualValues(t, 1, svc.LeaseLoadStats().Count("2.2.2.2"))
	for i, name := range []string{"one", "two"} {
		rows, err := store.Scoped(name).LoadLeases(context.Background())
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, []string{"us", "jp"}[i], rows[0].NodeID)
	}
}

func TestProfileIdentityMigratesAndKeepsLeasesAfterRename(t *testing.T) {
	db, err := sticky.OpenBoltLeaseStore(filepath.Join(t.TempDir(), "leases.db"))
	require.NoError(t, err)
	defer db.Close()
	old := testProfile("old-name", 10001, "US")
	old.StickyEnabled = true
	old.StickyTTLSeconds = 600
	src := &stubSource{nodes: []model.Proxy{{ID: "node", Country: "US", EgressIP: "1.1.1.1"}}}
	svc := New(Config{Profiles: []config.ListenerProfile{old}}, src, WithLeaseStore(db))
	_, ok := svc.profiles[0].selectConnectionNode(context.Background(), "example.com:443", "same-account")
	require.True(t, ok)
	require.NoError(t, svc.PersistLeases(context.Background()))
	c := config.Config{Entry: config.EntryConfig{Profiles: []config.ListenerProfile{old}}}
	c.EnsureClientIDs()
	c.Entry.Profiles[0].Name = "new-name"
	migrated := New(Config{Profiles: c.Entry.Profiles}, src, WithLeaseStore(db))
	require.NoError(t, migrated.profileErr)
	require.NoError(t, migrated.RestoreLeases(context.Background()))
	require.EqualValues(t, 1, migrated.LeaseLoadStats().Count("1.1.1.1"))
	require.NoError(t, db.Scoped(c.Entry.Profiles[0].ID).SaveLeases(context.Background(), nil))
	again := New(Config{Profiles: c.Entry.Profiles}, src, WithLeaseStore(db))
	require.NoError(t, again.RestoreLeases(context.Background()))
	require.EqualValues(t, 0, again.LeaseLoadStats().Count("1.1.1.1"))
}
