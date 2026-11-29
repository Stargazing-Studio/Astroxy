package source

import (
	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/singbox"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestRelayMihomoRoundtripPreservesHopOrder(t *testing.T) {
	p := model.Proxy{Name: "exit", Scheme: "http", Host: "exit.example", Port: 80, Relays: []model.RelayHop{{Name: "first", Scheme: "socks5", Host: "first.example", Port: 1080}, {Name: "second", Scheme: "http", Host: "second.example", Port: 8080}}}
	config, err := clash.GenerateMihomo([]model.Proxy{p}, nil)
	require.NoError(t, err)
	parsed, err := ParseClashYAML(config, "test")
	require.NoError(t, err)
	require.Len(t, parsed, 3)
	require.Len(t, parsed[2].Relays, 2)
	require.Equal(t, "first.example", parsed[2].Relays[0].Host)
	require.Equal(t, "second.example", parsed[2].Relays[1].Host)
	chain, err := singbox.Chain(p, "exit")
	require.NoError(t, err)
	require.Equal(t, "exit/relay/1", chain[1]["detour"])
	require.Equal(t, "exit/relay/2", chain[2]["detour"])
	require.False(t, clash.Renderable(p))
	_, ok := sub.URI(p)
	require.False(t, ok)
	require.False(t, sub.Renderable(p, "surge"))
}

func TestRelayImportRejectsCycleAndMissingHop(t *testing.T) {
	for _, parent := range []string{"a", "missing"} {
		_, err := ParseClashYAML([]byte("proxies:\n  - {name: a, type: http, server: exit.example, port: 80, dialer-proxy: "+parent+"}\n"), "test")
		require.Error(t, err)
	}
}
