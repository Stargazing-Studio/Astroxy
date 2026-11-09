package sub

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
)

func TestHTTPAndSocksSubscriptionRoundTrip(t *testing.T) {
	for _, scheme := range []string{model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks4, model.SchemeSocks5} {
		t.Run(scheme, func(t *testing.T) {
			p := model.Proxy{Host: "2001:db8::1", Port: 8080, Scheme: scheme, Username: "user + :@", Password: "secret + :@", Name: "node #1"}
			uri, ok := URI(p)
			require.True(t, ok)
			nodes, err := source.ParseSubscription([]byte(uri), "test")
			require.NoError(t, err)
			require.Len(t, nodes, 1)
			assert.Equal(t, p.Host, nodes[0].Host)
			assert.Equal(t, p.Port, nodes[0].Port)
			assert.Equal(t, p.Scheme, nodes[0].Scheme)
			assert.Equal(t, p.Username, nodes[0].Username)
			assert.Equal(t, p.Password, nodes[0].Password)
			assert.Equal(t, p.Name, nodes[0].Raw)
		})
	}
}
