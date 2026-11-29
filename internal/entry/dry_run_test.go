package entry

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestDryRunDoesNotAdvanceSelectorOrCreateLease(t *testing.T) {
	nodes := []model.Proxy{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}}
	svc := New(Config{Strategy: StrategyRoundRobin, AllowPrivateTargets: true, APIKeys: []APIKey{{ID: "client-id", Name: "client", Key: "key"}}}, &stubSource{nodes: nodes})
	for range 3 {
		result, err := svc.DryRun(context.Background(), DryRunInput{Target: "192.0.2.1:443", ClientID: "client-id"})
		require.NoError(t, err)
		require.Equal(t, "a", result.NodeID)
		require.Equal(t, 2, result.Candidates)
	}
	selected, ok := svc.snapshotSelector().Select(nodes)
	require.True(t, ok)
	require.Equal(t, "a", selected.ID)
	require.Empty(t, svc.sticky.AllLeases())
	require.Empty(t, svc.Connections(""))
}

func TestDryRunRulePolicyAndFeedbackMatchLiveSelection(t *testing.T) {
	nodes := []model.Proxy{{ID: "a", Country: "JP"}, {ID: "b", Country: "US"}}
	s := New(Config{AllowPrivateTargets: true, APIKeys: []APIKey{{ID: "owner", Name: "client", Key: "key", Policy: &config.ClientPolicy{Selection: model.SelectionSpec{Version: 1, Countries: []string{"JP"}}, BlockedDomains: []string{"blocked.example"}}}}}, &stubSource{nodes: nodes})
	ctx := context.Background()
	r, err := s.DryRun(ctx, DryRunInput{Target: "192.0.2.1", ClientID: "owner"})
	require.NoError(t, err)
	require.Equal(t, "a", r.NodeID)
	require.Len(t, r.Stages, 4)
	live, ok := s.selectConnectionNode(ctx, "192.0.2.1:443", "client")
	require.True(t, ok)
	require.Equal(t, live.ID, r.NodeID)
	r, err = s.DryRun(ctx, DryRunInput{Target: "blocked.example", ClientID: "owner"})
	require.NoError(t, err)
	require.Equal(t, RuleActionReject, r.Action)
	receipt := s.IssueDistributionReceipt("owner", "a", "192.0.2.1")
	require.NoError(t, s.Feedback("owner", "", FeedbackInput{Receipt: receipt, NodeID: "a", Target: "192.0.2.1", CooldownSeconds: 60}))
	r, err = s.DryRun(ctx, DryRunInput{Target: "192.0.2.1", ClientID: "owner"})
	require.NoError(t, err)
	require.Zero(t, r.Candidates)
	_, ok = s.selectConnectionNode(ctx, "192.0.2.1:443", "client")
	require.False(t, ok)
	s.feedback.receipts[receipt] = feedbackReceipt{ClientID: "owner", NodeID: "a", Target: "192.0.2.1", Expires: time.Now().Add(-time.Millisecond)}
	require.ErrorIs(t, s.Feedback("owner", "", FeedbackInput{Receipt: receipt, NodeID: "a", Target: "192.0.2.1", CooldownSeconds: 60}), ErrFeedback)
}

func TestDryRunReportsCapacityWithoutReservingIt(t *testing.T) {
	s := New(Config{AllowPrivateTargets: true, APIKeys: []APIKey{{ID: "a", Name: "client", Key: "secret", Policy: &config.ClientPolicy{MaxConnections: 1}}}}, &stubSource{nodes: []model.Proxy{{ID: "node"}}})
	_, release, err := s.authorizeClient(context.Background(), "client", "192.0.2.1:443")
	require.NoError(t, err)
	r, err := s.DryRun(context.Background(), DryRunInput{Target: "192.0.2.1", ClientID: "a"})
	require.NoError(t, err)
	require.Equal(t, RuleActionReject, r.Action)
	require.Contains(t, r.Reasons, "client_connections_exhausted")
	release()
	r, err = s.DryRun(context.Background(), DryRunInput{Target: "192.0.2.1", ClientID: "a"})
	require.NoError(t, err)
	require.Equal(t, "node", r.NodeID)
	require.Empty(t, s.clients.active)
}
