package api

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
	"github.com/stretchr/testify/require"
)

func TestEntrySubscriptionReportsOnlyItsClientUsage(t *testing.T) {
	quota := uint64(1000)
	expires := time.Now().Add(time.Hour)
	policy := &config.ClientPolicy{QuotaBytes: &quota, PeriodStart: time.Now(), ExpiresAt: &expires, Selection: model.SelectionSpec{Version: 1}}
	s, st, _, _ := newServer(t, func(c *config.Config) {
		c.Entry.APIKeys = []config.APIKeyConfig{{ID: "client", Name: "Team", Key: "key", Policy: policy}}
	})
	l := &usage.Ledger{Store: st}
	r := l.Open("client", policy)
	n, err := r.Take(context.Background(), 100)
	require.NoError(t, err)
	r.Record(n, 30, true)
	require.NoError(t, r.Close(context.Background()))
	for _, format := range []string{"clash", "mihomo", "sing-box", "v2ray", "plain", "surge", "quantumult", "loon"} {
		w := do(s, "GET", "/api/entry-sub?"+url.Values{"key": {"key"}, "entry": {"socks5://entry.example:1080"}, "format": {format}}.Encode(), "")
		require.Equal(t, 200, w.Code, w.Body.String())
		header := w.Header().Get("Subscription-Userinfo")
		require.Contains(t, header, "upload=30")
		require.Contains(t, header, "download=0")
		require.Contains(t, header, "total=1000")
		require.Contains(t, header, "expire=")
	}
	w := do(s, "GET", "/api/entry-sub?key=wrong&entry=socks5://entry.example:1080", "")
	require.Equal(t, 401, w.Code)
	w = do(s, "GET", "/api/entry-sub?key=key&entry=socks5://entry.example:1080&format=invalid", "")
	require.Equal(t, 400, w.Code)
	require.Empty(t, w.Header().Get("Subscription-Userinfo"))
	w = do(s, "GET", "/api/sub?token="+testSubToken, "")
	require.False(t, strings.Contains(w.Header().Get("Subscription-Userinfo"), "total="))
}
