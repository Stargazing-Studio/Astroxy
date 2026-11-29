package checker

import (
	"context"
	"net"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestCheckerBlocksPrivateProxyBeforePrecheck(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	p, _ := netguard.New(nil)
	c := New(1, 1, "https://example.com/generate_204", 1, WithEndpointPolicy(p))
	node := model.Proxy{ID: "private", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Scheme: model.SchemeHTTP, Enabled: true}
	checked := c.Check(context.Background(), []model.Proxy{node})
	require.Len(t, checked, 1)
	require.False(t, checked[0].Alive)
	require.Equal(t, "policy_blocked", checked[0].CheckSkipped)
	require.Contains(t, checked[0].CheckBlockError(), netguard.ErrDenied.Error())
	require.True(t, checked[0].LastCheck.IsZero())
}
