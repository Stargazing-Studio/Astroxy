package entry

import (
	"context"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestRegionPreferenceSelectionAndFallback(t *testing.T) {
	nodes := []model.Proxy{{ID: "us", Country: "US", LatencyMs: 1}, {ID: "de", Country: "de", LatencyMs: 100}}
	for _, strategy := range []string{StrategyRoundRobin, StrategyRandom, StrategyLeastLatency, StrategyLeastConnections, StrategyWeighted} {
		t.Run(strategy, func(t *testing.T) {
			cfg := Config{PreferredRegions: geo.RegionEurope}
			cfg.Strategy = strategy
			s := New(cfg, &stubSource{nodes: nodes})
			for range 5 {
				node, ok := s.selectConnectionNode(context.Background(), "example.com:443", "")
				require.True(t, ok)
				require.Equal(t, "de", node.ID)
			}
			node, ok := s.selectRetryNode(context.Background(), "example.com:443", "", map[string]struct{}{"de": {}}, nodes[1])
			require.True(t, ok)
			require.Equal(t, "us", node.ID)
			s.UpdateConfig(Config{PreferredRegions: geo.RegionOceania})
			node, ok = s.selectConnectionNode(context.Background(), "example.com:443", "")
			require.True(t, ok)
			require.NotEmpty(t, node.ID)
			s.UpdateConfig(Config{PreferredRegions: geo.RegionNorthAmerica})
			node, ok = s.selectConnectionNode(context.Background(), "example.com:443", "")
			require.True(t, ok)
			require.Equal(t, "us", node.ID)
		})
	}
}

func TestRegionPreferencePrecedesStickyButPreservesExplicitPin(t *testing.T) {
	cfg := Config{PreferredRegions: geo.RegionEurope}
	cfg.Sticky = StickyConfig{Enabled: true, TTLSeconds: 300}
	nodes := []model.Proxy{{ID: "de", Country: "DE", EgressIP: "1.1.1.1"}, {ID: "us", Country: "US", EgressIP: "8.8.8.8"}}
	s := New(cfg, &stubSource{nodes: nodes, byID: map[string]model.Proxy{"us": nodes[1]}})
	first, ok := s.selectConnectionNode(context.Background(), "example.com:443", "account")
	require.True(t, ok)
	require.Equal(t, "de", first.ID)
	cfg = Config{PreferredRegions: geo.RegionNorthAmerica}
	cfg.Sticky = StickyConfig{Enabled: true, TTLSeconds: 300}
	s.UpdateConfig(cfg)
	next, ok := s.selectConnectionNode(context.Background(), "example.com:443", "account")
	require.True(t, ok)
	require.Equal(t, "us", next.ID, "hot preference changes must replace the prior lease")
	s.UpdateConfig(Config{PreferredRegions: geo.RegionEurope})
	s.UpdateRules([]RuleConfig{{Match: "example.com", Target: "us", Action: RuleActionProxy}})
	pinned, ok := s.selectConnectionNode(context.Background(), "example.com:443", "account")
	require.True(t, ok)
	require.Equal(t, "us", pinned.ID)
}
