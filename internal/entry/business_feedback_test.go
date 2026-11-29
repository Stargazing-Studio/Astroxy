package entry

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"github.com/stretchr/testify/require"
)

func TestFeedbackScopesAndEverySelectionPath(t *testing.T) {
	a := model.Proxy{ID: "a", EgressIP: "1.1.1.1"}
	b := model.Proxy{ID: "b", EgressIP: "8.8.8.8"}
	s := New(Config{AllowPrivateTargets: true, APIKeys: []APIKey{{ID: "one", Name: "alice", Key: "a"}, {ID: "two", Name: "bob", Key: "b"}}}, &stubSource{nodes: []model.Proxy{a, b}})
	receipt := s.IssueDistributionReceipt("one", "a", "EXAMPLE.COM.:443")
	input := FeedbackInput{Receipt: receipt, NodeID: "a", Target: "example.com", CooldownSeconds: 60}
	require.ErrorIs(t, s.Feedback("two", "", input), ErrFeedback)
	require.ErrorIs(t, s.Feedback("one", "missing", input), ErrFeedback)
	require.NoError(t, s.Feedback("one", "", input))
	ctx := context.Background()
	got, ok := s.selectConnectionNode(ctx, "example.com:443", "alice")
	require.True(t, ok)
	require.Equal(t, "b", got.ID)
	require.Len(t, s.feedbackCandidates(ctx, []model.Proxy{a, b}, "other.com:443", "alice"), 2)
	require.Len(t, s.feedbackCandidates(ctx, []model.Proxy{a, b}, "example.com:443", "bob"), 2)
	_, ok = s.hedgeCandidate(ctx, b, "example.com:443", "alice", nil)
	require.False(t, ok)
	_, ok = s.selectRetryNode(ctx, "example.com:443", "alice", map[string]struct{}{"b": {}}, a)
	require.False(t, ok)
	result, err := s.DryRun(ctx, DryRunInput{Target: "192.0.2.1", ClientID: "one"})
	require.NoError(t, err)
	require.Equal(t, 2, result.Candidates)
	require.Len(t, s.Receipts("one", ""), 1)
	require.Empty(t, s.Receipts("two", ""))
	s.feedback.mu.Lock()
	s.feedback.cooldowns[feedbackKey{"one", "example.com", "a"}] = time.Now().Add(-time.Second)
	s.feedback.mu.Unlock()
	require.Len(t, s.feedbackCandidates(ctx, []model.Proxy{a, b}, "example.com:443", "alice"), 2)
}

func TestFeedbackKeepsBaseStickyLease(t *testing.T) {
	a := model.Proxy{ID: "a", EgressIP: "1.1.1.1"}
	b := model.Proxy{ID: "b", EgressIP: "8.8.8.8"}
	s := New(Config{Sticky: StickyConfig{Enabled: true, TTLSeconds: 600}, APIKeys: []APIKey{{ID: "one", Name: "alice", Key: "a"}}}, &stubSource{nodes: []model.Proxy{a, b}})
	s.sticky.CreateLease("one", sticky.Lease{NodeID: a.ID, EgressIP: a.EgressIP, ExpiryNs: time.Now().Add(time.Hour).UnixNano()})
	before, _ := s.sticky.GetLease("one")
	r := s.IssueDistributionReceipt("one", "a", "a.com")
	require.NoError(t, s.Feedback("one", "", FeedbackInput{Receipt: r, NodeID: "a", Target: "a.com", CooldownSeconds: 60}))
	node, ok := s.stickySelect("a.com:443", "alice", []model.Proxy{a, b})
	require.True(t, ok)
	require.Equal(t, "b", node.ID)
	after, _ := s.sticky.GetLease("one")
	require.Equal(t, before, after)
	node, ok = s.stickySelect("b.com:443", "alice", []model.Proxy{a, b})
	require.True(t, ok)
	require.Equal(t, "a", node.ID)
}

func TestSessionsAreOwnedOpaqueAndRotateKnownExit(t *testing.T) {
	s := New(Config{DynamicRouting: true}, &stubSource{nodes: []model.Proxy{{ID: "same", Country: "JP", EgressIP: "1.1.1.1"}, {ID: "new", Country: "JP", EgressIP: "8.8.8.8"}, {ID: "wrong-country", Country: "US", EgressIP: "9.9.9.9"}}})
	route := dynamicRoute{Active: true, Country: "JP", Session: "job", TTL: 600}
	key := route.accountKey("alice")
	s.sticky.CreateLease(key, sticky.Lease{NodeID: "old", EgressIP: "1.1.1.1", ExpiryNs: time.Now().Add(time.Hour).UnixNano()})
	list := s.Sessions("alice", "")
	require.Len(t, list, 1)
	require.NotEmpty(t, list[0].ID)
	require.NotContains(t, list[0].ID, "alice")
	require.Empty(t, s.Sessions("bob", ""))
	input := RotateSessionInput{Generation: list[0].Generation, IdempotencyKey: "op-one"}
	_, err := s.RotateSession(context.Background(), "bob", "", list[0].ID, input)
	require.ErrorIs(t, err, sticky.ErrRotateConflict)
	got, err := s.RotateSession(context.Background(), "alice", "", list[0].ID, input)
	require.NoError(t, err)
	require.Equal(t, "new", got.NodeID)
	require.Equal(t, list[0].Generation+1, got.Generation)
	again, err := s.RotateSession(context.Background(), "alice", "", list[0].ID, input)
	require.NoError(t, err)
	require.Equal(t, got, again)
	input.IdempotencyKey = "late"
	_, err = s.RotateSession(context.Background(), "alice", "", list[0].ID, input)
	require.ErrorIs(t, err, sticky.ErrRotateConflict)
}
