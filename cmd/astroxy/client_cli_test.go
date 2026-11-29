package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClientEnvironmentPreservesCredentialsAndArguments(t *testing.T) {
	key := "a'\"$(exit):@&"
	proxy, err := clientEntryURL("socks5h://[::1]:1080", key, "jp", "residential", "job", 600)
	require.NoError(t, err)
	u, err := url.Parse(proxy)
	require.NoError(t, err)
	password, _ := u.User.Password()
	require.Equal(t, key, password)
	require.Equal(t, "astroxy;cc=JP;type=residential;session=job;ttl=600", u.User.Username())
	values := proxyEnvironment(proxy, false)
	env := mergeProxyEnvironment([]string{"PATH=keep", "Http_Proxy=old", "no_proxy=*"}, values)
	require.Contains(t, env, "PATH=keep")
	require.NotContains(t, env, "Http_Proxy=old")
	require.Contains(t, env, "NO_PROXY=")
	for _, shell := range []string{"bash", "powershell"} {
		output, err := renderProxyEnvironment(values, shell)
		require.NoError(t, err)
		require.Contains(t, output, "HTTP_PROXY")
	}
	_, err = renderProxyEnvironment(values, "cmd")
	require.Error(t, err)
	_, err = clientEntryURL("socks5h://localhost:1080", "", "JP", "", "", 600)
	require.Error(t, err)
}

func TestClientExecHelper(t *testing.T) {
	if os.Getenv("ASTROXY_CLI_TEST_CHILD") != "1" {
		return
	}
	start := 0
	for i, v := range os.Args {
		if v == "--" {
			start = i + 1
			break
		}
	}
	b, _ := json.Marshal(map[string]any{"args": os.Args[start:], "proxy": os.Getenv("HTTPS_PROXY"), "noProxy": os.Getenv("NO_PROXY")})
	fmt.Println(string(b))
	os.Exit(7)
}
func TestClientExecForwardsArgvAndExitCode(t *testing.T) {
	t.Setenv("ASTROXY_CLI_TEST_CHILD", "1")
	t.Setenv("ASTROXY_KEY", "secret")
	t.Setenv("NO_PROXY", "*")
	var out, diagnostics bytes.Buffer
	args := []string{"--entry", "socks5h://127.0.0.1:1080", "--cc", "US", "--", os.Args[0], "-test.run=^TestClientExecHelper$", "--", "two words", "$(whoami)", "a'b", ""}
	require.Equal(t, 7, runClientCLI("exec", args, &out, &diagnostics), diagnostics.String())
	var result struct {
		Args           []string
		Proxy, NoProxy string
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	require.Equal(t, args[len(args)-4:], result.Args)
	require.Empty(t, result.NoProxy)
	parsed, err := url.Parse(result.Proxy)
	require.NoError(t, err)
	require.Equal(t, "astroxy;cc=US", parsed.User.Username())
}
func TestClientProfileAndStdoutContract(t *testing.T) {
	t.Setenv("TEAM_KEY", "secret")
	path := filepath.Join(t.TempDir(), "clients.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"work":{"entry":"socks5h://127.0.0.1:1080","key_env":"TEAM_KEY"}}`), 0600))
	var out, diagnostics bytes.Buffer
	require.Zero(t, runClientCLI("env", []string{"--profile", "work", "--profiles", path, "--shell", "bash"}, &out, &diagnostics), diagnostics.String())
	require.Empty(t, diagnostics.String())
	require.True(t, strings.HasPrefix(out.String(), "export HTTP_PROXY="))
	require.Contains(t, out.String(), "secret")
}
func TestClientNodeModeDoesNotFollowRedirects(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		require.Equal(t, "client-key", r.Header.Get("X-API-Key"))
		require.Equal(t, "http,https,socks5", r.URL.Query().Get("protocol"))
		w.Header().Set("Location", "https://other.example/")
		w.WriteHeader(302)
	}))
	defer srv.Close()
	_, err := clientNodeURL(context.Background(), srv.URL, "client-key", "JP", "")
	require.Error(t, err)
	require.Equal(t, 1, requests)
	_, err = clientNodeURL(context.Background(), "http://remote.example", "client-key", "", "")
	require.Error(t, err)
}
