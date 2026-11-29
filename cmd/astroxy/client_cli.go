package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type clientProfile struct {
	Entry  string `json:"entry"`
	Server string `json:"server"`
	KeyEnv string `json:"key_env"`
}

func runClientCLI(action string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("astroxy "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	profileName := fs.String("profile", "", "named client profile")
	profileFile := fs.String("profiles", "", "client profiles JSON file")
	entryURL := fs.String("entry", os.Getenv("ASTROXY_ENTRY"), "SOCKS5 entry URL (default socks5h://127.0.0.1:1080)")
	server := fs.String("server", os.Getenv("ASTROXY_SERVER"), "center URL for explicit node mode")
	keyEnv := fs.String("key-env", "ASTROXY_KEY", "environment variable containing client key")
	mode := fs.String("mode", "entry", "entry or node (direct node bypasses entry limits)")
	country := fs.String("cc", "", "two-letter country; entry requires dynamic routing")
	quality := fs.String("type", "", "exit type; entry requires dynamic routing")
	session := fs.String("session", "", "sticky session name")
	ttl := fs.Int("ttl", 600, "sticky session seconds")
	shell := fs.String("shell", "", "bash or powershell (env only)")
	keepNoProxy := fs.Bool("keep-no-proxy", false, "preserve NO_PROXY exclusions")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if action == "exec" && len(fs.Args()) == 0 {
		fmt.Fprintln(stderr, "exec requires -- followed by a command and its arguments")
		return 2
	}
	if action == "env" && len(fs.Args()) != 0 {
		fmt.Fprintln(stderr, "env does not accept a command")
		return 2
	}
	if *profileName != "" {
		path := *profileFile
		if path == "" {
			dir, err := os.UserConfigDir()
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			path = filepath.Join(dir, "astroxy", "clients.json")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(stderr, "read client profiles:", err)
			return 1
		}
		var profiles map[string]clientProfile
		if len(b) > 1<<20 || json.Unmarshal(b, &profiles) != nil {
			fmt.Fprintln(stderr, "invalid client profiles JSON")
			return 2
		}
		profile, ok := profiles[*profileName]
		if !ok {
			fmt.Fprintln(stderr, "client profile not found")
			return 2
		}
		provided := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
		if !provided["entry"] && profile.Entry != "" {
			*entryURL = profile.Entry
		}
		if !provided["server"] && profile.Server != "" {
			*server = profile.Server
		}
		if !provided["key-env"] && profile.KeyEnv != "" {
			*keyEnv = profile.KeyEnv
		}
	}
	if *entryURL == "" {
		*entryURL = "socks5h://127.0.0.1:1080"
	}
	key := os.Getenv(*keyEnv)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var proxy string
	var err error
	switch *mode {
	case "entry":
		proxy, err = clientEntryURL(*entryURL, key, *country, *quality, *session, *ttl)
	case "node":
		if *session != "" {
			err = errors.New("sticky sessions require entry mode")
		} else {
			proxy, err = clientNodeURL(ctx, *server, key, *country, *quality)
		}
	default:
		err = errors.New("mode must be entry or node")
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	values := proxyEnvironment(proxy, *keepNoProxy)
	if action == "env" {
		if *shell == "" {
			if runtime.GOOS == "windows" {
				*shell = "powershell"
			} else {
				*shell = "bash"
			}
		}
		output, err := renderProxyEnvironment(values, *shell)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		fmt.Fprint(stdout, output)
		return 0
	}
	command := exec.CommandContext(ctx, fs.Args()[0], fs.Args()[1:]...)
	command.Env = mergeProxyEnvironment(os.Environ(), values)
	command.Stdin = os.Stdin
	command.Stdout = stdout
	command.Stderr = stderr
	configureClientCommand(command)
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return 130
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		fmt.Fprintln(stderr, "start command:", err)
		return 1
	}
	return 0
}

func clientEntryURL(raw, key, country, quality, session string, ttl int) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("entry must be a proxy URL without a path or query")
	}
	if u.Scheme != "socks5" && u.Scheme != "socks5h" && u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("entry scheme must be socks5h, socks5, http or https")
	}
	if country != "" {
		country = strings.ToUpper(country)
		if len(country) != 2 || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
			return "", errors.New("cc must be a two-letter country")
		}
	}
	if ttl < 1 || ttl > 86400 {
		return "", errors.New("ttl must be 1-86400 seconds")
	}
	if session != "" {
		if len(session) > 64 || strings.IndexFunc(session, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
		}) >= 0 {
			return "", errors.New("session accepts letters, digits, hyphen and underscore")
		}
	}
	if quality != "" && !strings.Contains("|residential|datacenter|vpn|tor|proxy|unknown|", "|"+quality+"|") {
		return "", errors.New("unsupported exit type")
	}
	if country != "" || quality != "" || session != "" {
		if key == "" && u.User != nil {
			key, _ = u.User.Password()
		}
		if key == "" {
			return "", errors.New("dynamic routing requires a client key in the selected environment variable")
		}
		username := "astroxy"
		if country != "" {
			username += ";cc=" + country
		}
		if quality != "" {
			username += ";type=" + quality
		}
		if session != "" {
			username += fmt.Sprintf(";session=%s;ttl=%d", session, ttl)
		}
		u.User = url.UserPassword(username, key)
	} else if key != "" {
		u.User = url.UserPassword("astroxy", key)
	}
	u.Path = ""
	return u.String(), nil
}

func clientNodeURL(ctx context.Context, raw, key, country, quality string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("node mode requires a center URL")
	}
	ip := net.ParseIP(u.Hostname())
	local := strings.EqualFold(u.Hostname(), "localhost") || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return "", errors.New("remote center requires HTTPS")
	}
	if key == "" {
		return "", errors.New("node mode requires a client key")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/distribute"
	q := url.Values{"format": {"json"}, "count": {"1"}, "strategy": {"least-latency"}, "protocol": {"http,https,socks5"}, "client": {"env"}}
	if country != "" {
		q.Set("country", strings.ToUpper(country))
	}
	if quality != "" {
		q.Set("qualityType", quality)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-API-Key", key)
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("center redirects are not followed") }}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("could not reach the center")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("center returned HTTP %d", resp.StatusCode)
	}
	var body struct {
		Nodes []struct {
			URI string `json:"uri"`
		} `json:"nodes"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body) != nil || len(body.Nodes) == 0 {
		return "", errors.New("no compatible node was returned")
	}
	nodeURL, parseErr := url.Parse(body.Nodes[0].URI)
	if parseErr != nil {
		return "", errors.New("returned node URI is invalid")
	}
	nodeURL.Fragment = ""
	nodeURL.RawFragment = ""
	if nodeURL.Scheme == "socks5" {
		nodeURL.Scheme = "socks5h"
	}
	proxy, err := clientEntryURL(nodeURL.String(), "", "", "", "", 600)
	if err != nil {
		return "", errors.New("returned node requires a dedicated proxy client")
	}
	return proxy, nil
}

func proxyEnvironment(proxy string, keep bool) []string {
	out := []string{"HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy, "ALL_PROXY=" + proxy, "http_proxy=" + proxy, "https_proxy=" + proxy, "all_proxy=" + proxy}
	if !keep {
		out = append(out, "NO_PROXY=", "no_proxy=")
	}
	return out
}
func mergeProxyEnvironment(base, values []string) []string {
	replaced := map[string]bool{}
	for _, v := range values {
		k, _, _ := strings.Cut(v, "=")
		replaced[strings.ToUpper(k)] = true
	}
	out := make([]string, 0, len(base)+len(values))
	for _, v := range base {
		k, _, _ := strings.Cut(v, "=")
		if !replaced[strings.ToUpper(k)] {
			out = append(out, v)
		}
	}
	return append(out, values...)
}
func renderProxyEnvironment(values []string, shell string) (string, error) {
	var b strings.Builder
	for _, v := range values {
		k, value, _ := strings.Cut(v, "=")
		switch shell {
		case "bash":
			fmt.Fprintf(&b, "export %s='%s'\n", k, strings.ReplaceAll(value, "'", "'\"'\"'"))
		case "powershell":
			fmt.Fprintf(&b, "$env:%s = '%s'\n", k, strings.ReplaceAll(value, "'", "''"))
		default:
			return "", errors.New("shell must be bash or powershell")
		}
	}
	return b.String(), nil
}
