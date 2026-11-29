package entry

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestClientPolicyCapacityDomainsAndCandidates(t *testing.T) {
	p := &config.ClientPolicy{Selection: model.SelectionSpec{Version: 1, Countries: []string{"JP"}}, MaxConnections: 1, MaxNetworkConnections: 1, BlockedDomains: []string{"*.blocked.example"}}
	s := New(Config{APIKeys: []APIKey{{ID: "a", Name: "alice", Key: "key", Policy: p}}}, nil)
	_, _, err := s.authorizeClient(context.Background(), "alice", "sub.blocked.example:443")
	require.ErrorIs(t, err, ErrClientPolicy)
	ctx, release, err := s.authorizeClient(context.Background(), "alice", "target.example:443")
	require.NoError(t, err)
	_, _, err = s.authorizeClient(context.Background(), "alice", "other.example:443")
	require.ErrorIs(t, err, ErrClientPolicy)
	a := model.Proxy{ID: "a", Country: "JP", EgressIP: "1.1.1.1"}
	b := model.Proxy{ID: "b", Country: "US"}
	c := a
	c.ID = "exclusive"
	c.AllowedClientIDs = []string{"other"}
	require.Equal(t, []model.Proxy{a}, s.clientCandidates(ctx, []model.Proxy{a, b, c}, "alice"))
	free, err := reserveNetwork(ctx, a, "target.example:443")
	require.NoError(t, err)
	a.EgressIP = "1.1.1.2"
	_, err = reserveNetwork(ctx, a, "target.example:80")
	require.ErrorIs(t, err, ErrClientPolicy)
	other, err := reserveNetwork(ctx, a, "other.example:443")
	require.NoError(t, err)
	other()
	other()
	free()
	free()
	release()
	release()
	_, again, err := s.authorizeClient(context.Background(), "alice", "target.example:443")
	require.NoError(t, err)
	again()
	require.Empty(t, s.clients.active)
	require.Empty(t, s.clients.networks)
	expired := time.Now().Add(-time.Second)
	p.ExpiresAt = &expired
	_, ok := s.ValidateAPIKey("key")
	require.False(t, ok)
}
