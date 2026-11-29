package checker

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestUnsupportedAndPolicyBlockedAreUnmeasured(t *testing.T) {
	for _, stage := range []string{"unsupported", "tcp", "target"} {
		t.Run(stage, func(t *testing.T) {
			now := time.Now().Add(-time.Minute)
			p := model.Proxy{ID: "p", Host: "proxy.example", Port: 80, Scheme: "http", Enabled: true, Alive: true, LastCheck: now, SuccessCount: 3}
			dialer := &stubDialer{}
			doer := &stubDoer{}
			if stage == "unsupported" {
				p.Scheme = "vmess"
				p.Transport = &model.Transport{Network: "ws"}
			}
			if stage == "tcp" {
				dialer.fail = map[string]error{addr(p): netguard.ErrDenied}
			}
			if stage == "target" {
				doer.errs = map[string]error{p.Host: netguard.ErrDenied}
			}
			c := New(1, 1, "https://target.example", 1, WithDialer(dialer), WithDoer(doer))
			got := c.Check(context.Background(), []model.Proxy{p})[0]
			require.NotEmpty(t, got.CheckSkipped)
			require.Equal(t, got.CheckSkipped, got.Observation.Skipped)
			require.Equal(t, now, got.LastCheck)
			require.Equal(t, p.Alive, got.Alive)
			require.Equal(t, 3, got.SuccessCount)
			require.False(t, got.HealthFresh(time.Now()))
		})
	}
}
