package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/stretchr/testify/require"
	"testing"
)

type pacListener struct{ status entry.ListenerStatus }

func (p pacListener) Disabled() bool                       { return false }
func (p pacListener) Active() (bool, bool)                 { return p.status.HTTP, p.status.SOCKS }
func (p pacListener) ListenerStatus() entry.ListenerStatus { return p.status }

func TestPACRequiresTokenAndUsesRunningProfile(t *testing.T) {
	s, _, _, _ := newServer(t)
	s.SetSubToken("pac-token")
	s.entry = pacListener{entry.ListenerStatus{Profiles: []entry.ProfileListenerStatus{{Name: "US", Ports: []int{12001}}}}}
	s.startupConfig.Entry.Profiles = []config.ListenerProfile{{Name: "US", Rules: []config.RuleConfig{{Match: "local.example", Action: "direct"}}}}
	s.cfg.Entry.Profiles = []config.ListenerProfile{{Name: "US", PortStart: 13001, Rules: []config.RuleConfig{{Match: "different.example", Action: "direct"}}}}
	require.Equal(t, 401, do(s, "GET", "/api/sub/pac?profile=US&host=pool.example", "", nil).Code)
	w := do(s, "GET", "/api/sub/pac?token=pac-token&profile=US&host=pool.example", "", nil)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "pool.example:12001")
	require.Contains(t, w.Body.String(), "local.example")
	require.NotContains(t, w.Body.String(), "different.example")
	require.Equal(t, "private, max-age=60", w.Header().Get("Cache-Control"))
	require.NotContains(t, w.Body.String(), "pac-token")
	require.Equal(t, 400, do(s, "GET", "/api/sub/pac?token=pac-token&host=pool.example", "", nil).Code)
}
