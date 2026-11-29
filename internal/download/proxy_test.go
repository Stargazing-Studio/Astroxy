package download

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAutomaticProxySelection(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		env          map[string]string
		want         string
		system       bool
	}{
		{"system", "https://source.example", nil, "http://127.0.0.1:7890", true},
		{"https", "https://source.example", map[string]string{"HTTPS_PROXY": "http://proxy.example:8080"}, "http://proxy.example:8080", false},
		{"all", "https://source.example", map[string]string{"all_proxy": "socks5://127.0.0.1:7891"}, "socks5://127.0.0.1:7891", false},
		{"env-bypass", "https://source.example", map[string]string{"HTTPS_PROXY": "http://proxy.example:8080", "NO_PROXY": "source.example"}, "", false},
		{"system-bypass", "https://source.example", map[string]string{"NO_PROXY": "source.example"}, "", false},
		{"local", "http://localhost:8080", nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := http.NewRequest("GET", tc.target, nil)
			called := false
			u, err := automaticProxy(r, func(k string) string { return tc.env[k] }, func(*http.Request) (*url.URL, error) { called = true; return url.Parse("http://127.0.0.1:7890") })
			require.NoError(t, err)
			if tc.want == "" {
				require.Nil(t, u)
			} else {
				require.Equal(t, tc.want, u.String())
			}
			require.Equal(t, tc.system, called)
		})
	}
}

func TestWindowsProxyFormatsAndBypass(t *testing.T) {
	for _, tc := range []struct{ target, server, bypass, want string }{
		{"https://source.example/feed", "127.0.0.1:7890", "", "http://127.0.0.1:7890"},
		{"https://source.example", "http=localhost:8080;https=localhost:7890", "", "http://localhost:7890"},
		{"https://source.example", "http=localhost:8080;socks=localhost:1080", "", "socks5://localhost:1080"},
		{"https://source.example", "http=localhost:8080", "", ""},
		{"https://source.example", "127.0.0.1:7890", "*.example", ""},
		{"http://intranet", "127.0.0.1:7890", "<local>", ""},
		{"http://192.168.1.3", "127.0.0.1:7890", "192.168.*", ""},
	} {
		r, _ := http.NewRequest("GET", tc.target, nil)
		u, err := windowsProxy(r, tc.server, tc.bypass)
		require.NoError(t, err)
		if tc.want == "" {
			require.Nil(t, u)
		} else {
			require.Equal(t, tc.want, u.String())
		}
	}
}

func TestProxySettingsValidation(t *testing.T) {
	for _, value := range []string{"", "auto", "direct", "http://127.0.0.1:7890", "https://proxy.example:8443", "socks5h://[::1]:1080"} {
		require.NoError(t, Validate(value))
	}
	for _, value := range []string{"127.0.0.1:7890", "ftp://host:21", "http://host:0", "http://host:70000", "http://host/path", "http://host?x=1", "http://host#frag", "http://user:secret@host"} {
		require.Error(t, Validate(value), value)
	}
	_, err := ParseProxy("http://user:do-not-print@host:bad")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "do-not-print")
}
