package sub

import (
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestNamedNodesPreservesIdentityAndSanitizesOutput(t *testing.T) {
	p := model.Proxy{ID: "original", Host: "proxy.example", Port: 8080, Scheme: "http", Country: "JP", Name: "Ad\n[Proxy]", LatencyMs: 123}
	out, err := NamedNodes([]model.Proxy{p, p}, "{{flag}} {{cc}} | {{latency}}ms | {{name}}")
	require.NoError(t, err)
	require.Contains(t, out[0].Name, "JP | 123ms")
	require.NotContains(t, out[0].Name, "\n")
	require.NotEqual(t, out[0].Name, out[1].Name)
	require.Equal(t, p.ID, out[0].ID)
	require.Equal(t, model.ConfigHashOf(p), model.ConfigHashOf(out[0]))
	require.Equal(t, "Ad\n[Proxy]", p.Name)
	_, err = NamedNodes([]model.Proxy{p}, "{{eval}}")
	require.Error(t, err)
	_, err = NamedNodes([]model.Proxy{p}, "{{cc}")
	require.Error(t, err)
}
