package pac

import (
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
	"os/exec"
	"strings"
	"testing"
)

func TestPACUsesEntryDomainSemantics(t *testing.T) {
	body, err := Generate("proxy.example", 7890, []config.RuleConfig{{Match: "*.internal.example", Action: "direct"}, {Match: "blocked.example", Action: "reject"}, {Match: "exact.example", Action: "direct"}})
	require.NoError(t, err)
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable for generated JavaScript execution")
	}
	script := body + `console.log(JSON.stringify(['x.internal.example','internal.example','blocked.example','exact.example','198.51.100.1','[::1]','other.example'].map(h=>FindProxyForURL('https://'+h,h))));`
	cmd := exec.Command(path, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var results []string
	require.NoError(t, json.Unmarshal(out, &results))
	require.Equal(t, []string{"DIRECT", "PROXY proxy.example:7890", "PROXY proxy.example:7890", "DIRECT", "PROXY proxy.example:7890", "PROXY proxy.example:7890", "PROXY proxy.example:7890"}, results)
	for _, host := range []string{"proxy.example; DIRECT", "host\nalert(1)", "https://proxy.example", "user@proxy.example"} {
		_, err = Generate(host, 7890, nil)
		require.Error(t, err)
	}
	_, err = Generate("::1", 7890, nil)
	require.NoError(t, err)
}
