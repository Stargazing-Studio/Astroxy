package model

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestRelayIdentityUsesConnectionSnapshot(t *testing.T) {
	p := Proxy{Scheme: SchemeHTTP, Host: "exit.example", Port: 80}
	original := ProxyIdentity(p)
	p.Relays = []RelayHop{{Name: "first", Scheme: SchemeSocks5, Host: "relay.example", Port: 1080}}
	require.NoError(t, p.ValidateRelay())
	require.NotEqual(t, original, ProxyIdentity(p))
	withRelay := ProxyIdentity(p)
	p.Relays[0].Name = "renamed"
	require.Equal(t, withRelay, ProxyIdentity(p))
	p.Relays[0].Port++
	require.NotEqual(t, withRelay, ProxyIdentity(p))
	p.Relays = []RelayHop{p.RelayHop()}
	require.Error(t, p.ValidateRelay())
}
