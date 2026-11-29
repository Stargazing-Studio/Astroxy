package source

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestVLESSXHTTPFieldsSurviveParsing(t *testing.T) {
	p, ok := parseVless("vless://custom-user@proxy.example:443?type=xhttp&security=tls&host=front.example&path=%2Fsplit&mode=packet-up&extra=%7B%22noGRPCHeader%22%3Atrue%7D#test")
	require.True(t, ok)
	require.Equal(t, "custom-user", p.Password)
	require.Equal(t, "packet-up", p.Transport.XHTTPOpts["mode"])
	require.Equal(t, "/split", p.Transport.XHTTPOpts["path"])
	require.Equal(t, true, p.Transport.XHTTPOpts["extra"].(map[string]any)["noGRPCHeader"])
	_, ok = parseVless("vless://id@proxy.example:443?type=xhttp&extra=invalid")
	require.False(t, ok)
}
