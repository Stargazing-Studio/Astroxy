package checker

import (
	"context"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestDNSProviderFailureDoesNotCountAsDeadProxy(t *testing.T) {
	for _, stage := range []string{"tcp", "target"} {
		t.Run(stage, func(t *testing.T) {
			p := model.Proxy{Host: "proxy.example", Port: 443, Scheme: "https", Alive: true, LastCheck: time.Now().Add(-time.Minute), FailureCount: 2}
			dialer := &stubDialer{}
			doer := &stubDoer{}
			if stage == "tcp" {
				dialer.fail = map[string]error{addr(p): netguard.ErrDNSUnavailable}
			} else {
				doer.errs = map[string]error{p.Host: netguard.ErrDNSUnavailable}
			}
			c := New(1, 1, "https://target.example", 1, WithDialer(dialer), WithDoer(doer))
			got := c.Check(context.Background(), []model.Proxy{p})[0]
			require.Equal(t, "dns_unavailable", got.CheckSkipped)
			require.Equal(t, p.LastCheck, got.LastCheck)
			require.Equal(t, p.FailureCount, got.FailureCount)
		})
	}
}
