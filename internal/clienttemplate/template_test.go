package clienttemplate

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTemplateBoundsAndGeneratedFields(t *testing.T) {
	for _, tc := range []struct{ format, raw string }{
		{"sing-box", `{"outbounds":[]}`}, {"mihomo", "proxies: []"}, {"sing-box", "null"}, {"sing-box", `{"route":42}`},
		{"mihomo", "dns: &loop\n  child: *loop"}, {"mihomo", "rules: [MATCH,missing]"},
	} {
		_, err := Parse(tc.format, tc.raw)
		require.Error(t, err, tc.raw)
	}
	out, err := Parse("sing-box", `{"route":{"rules":[]}}`)
	require.NoError(t, err)
	require.Equal(t, "ASTROXY", out["route"].(map[string]any)["final"])
}
