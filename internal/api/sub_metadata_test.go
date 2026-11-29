package api

import (
	"context"
	"encoding/base64"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"mime"
	"net/url"

	"strings"
	"testing"
	"time"
)

func TestSubscriptionMetadataMatchesEveryOutput(t *testing.T) {
	s, st, _, _ := newServer(t)
	token := loginOK(t, s)
	require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "p", Scheme: "http", Host: "proxy.example", Port: 8080, Enabled: true, Alive: true, LastCheck: time.Now(), UploadTotal: 100, DownloadTotal: 200}))
	for _, format := range []string{"clash", "mihomo", "sing-box", "v2ray", "plain", "surge", "quantumult", "loon"} {
		for _, path := range []string{"/api/sub?token=" + url.QueryEscape(testSubToken) + "&format=", "/api/distribute?format="} {
			t.Run(path+format, func(t *testing.T) {
				w := do(s, "GET", path+format, token)
				require.Equal(t, 200, w.Code, w.Body.String())
				require.Empty(t, w.Header().Get("Subscription-Userinfo"), "node aggregate is not a client quota")
				require.Equal(t, "1", w.Header().Get("Profile-Update-Interval"))
				title := w.Header().Get("Profile-Title")
				require.Contains(t, title, "base64:")
				decoded, err := base64.StdEncoding.DecodeString(title[len("base64:"):])
				require.NoError(t, err)
				require.NotEmpty(t, decoded)
				_, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
				require.NoError(t, err)
				require.NotEmpty(t, params["filename"])
				require.Contains(t, w.Header().Get("Cache-Control"), "private")
			})
		}
	}
}

func TestSubscriptionMetadataSettingsAndMerge(t *testing.T) {
	s, _, _, _ := newServer(t)
	token := loginOK(t, s)
	w := do(s, "PUT", "/api/config", token, []byte(`{"subscription":{"title":"东京代理","updateIntervalHours":12}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	w = do(s, "PUT", "/api/config", token, []byte(`{"subscription":{"updateIntervalHours":6}}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	srv := subTestServer("http://192.0.2.1:8080", "text/plain")
	defer srv.Close()
	s.subscriptionClient = srv.Client()
	for _, format := range []string{"clash", "mihomo", "sing-box", "v2ray", "plain", "surge", "quantumult", "loon"} {
		for _, path := range []string{"/api/sub?token=" + testSubToken, "/api/distribute?count=1", "/api/sub/merge?token=" + testSubToken + "&url=" + url.QueryEscape(srv.URL)} {
			w := do(s, "GET", path+"&format="+format, token)
			require.Equal(t, 200, w.Code, w.Body.String())
			require.Equal(t, "6", w.Header().Get("Profile-Update-Interval"))
			title, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(w.Header().Get("Profile-Title"), "base64:"))
			require.NoError(t, err)
			require.Equal(t, "东京代理", string(title))
			require.Contains(t, w.Header().Get("Content-Disposition"), "filename*=")
			_, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(params["filename"], "东京代理."))
		}
	}
	for _, body := range []string{`{"subscription":null}`, `{"subscription":{"title":"bad\r\nheader"}}`, `{"subscription":{"updateIntervalHours":169}}`} {
		w := do(s, "PUT", "/api/config", token, []byte(body))
		require.Equal(t, 400, w.Code, w.Body.String())
	}
}
