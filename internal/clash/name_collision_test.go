package clash

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestNodeNamesCannotCollideWithGroupsOrBuiltins(t *testing.T) {
	ps := make([]model.Proxy, 0)
	for _, name := range []string{"ALL", "by-country", "by-tier", "country-US", "tier-auto", "DIRECT", "REJECT", "ALL-2"} {
		ps = append(ps, model.Proxy{Name: name, Scheme: model.SchemeHTTP, Host: "192.0.2.1", Port: 8080, Country: "US", Alive: true})
	}
	data, err := Generate(ps, Options{})
	require.NoError(t, err)
	var cfg clashConfig
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	used := map[string]bool{"DIRECT": true, "REJECT": true}
	for _, g := range cfg.Groups {
		used[g.Name] = true
	}
	for _, p := range cfg.Proxies {
		assert.False(t, used[p.Name], p.Name)
		used[p.Name] = true
	}
	for _, g := range cfg.Groups {
		for _, ref := range g.Proxies {
			assert.NotEqual(t, g.Name, ref)
			assert.True(t, used[ref], ref)
		}
	}
}
