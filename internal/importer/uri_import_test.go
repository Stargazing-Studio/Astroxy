package importer

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAutoImportHTTPProxyCredentialsAndMixedRawList(t *testing.T) {
	res := Parse("http://alice:p%40ss@127.0.0.1:18092#named\nsocks5://bob:pw@[2001:db8::1]:1080\n127.0.0.2:8080\nhttp://broken\n", FormatAuto)
	require.Len(t, res.Valid, 3)
	require.Equal(t, 1, res.Invalid)
	require.Equal(t, "127.0.0.1", res.Valid[0].Host)
	require.Equal(t, "alice", res.Valid[0].Username)
	require.Equal(t, "p@ss", res.Valid[0].Password)
	require.Equal(t, "2001:db8::1", res.Valid[1].Host)
	require.Equal(t, "socks5", res.Valid[1].Scheme)
}
