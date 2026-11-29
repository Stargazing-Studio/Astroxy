package outboundengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/singbox"
	"github.com/Stargazing-Studio/Astroxy/internal/xray"
)

type Config struct {
	Enabled      bool   `json:"enabled" yaml:"enabled"`
	Path         string `json:"path" yaml:"path"`
	XrayPath     string `json:"xrayPath,omitempty" yaml:"xray_path,omitempty"`
	MaxProcesses int    `json:"maxProcesses" yaml:"max_processes"`
	BatchSize    int    `json:"batchSize" yaml:"batch_size"`
}

func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	if c.Path == "" && c.XrayPath == "" || c.Path != "" && !filepath.IsAbs(c.Path) || c.XrayPath != "" && !filepath.IsAbs(c.XrayPath) {
		return errors.New("external core requires an absolute executable path")
	}
	if c.MaxProcesses < 1 || c.MaxProcesses > 4 || c.BatchSize < 1 || c.BatchSize > 128 {
		return errors.New("core processes must be 1–4 and batch size 1–128")
	}
	return nil
}

type batch struct {
	cmd     *exec.Cmd
	done    chan struct{}
	port    int
	secret  string
	nodes   map[string]string
	refs    int
	created time.Time
}
type Engine struct {
	config  Config
	policy  *netguard.Policy
	verify  bool
	list    func(context.Context) ([]model.Proxy, error)
	gate    chan struct{}
	mu      sync.Mutex
	closed  bool
	batches []*batch
}

func New(ctx context.Context, c Config, policy *netguard.Policy, verify bool, list func(context.Context) ([]model.Proxy, error)) (*Engine, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if !c.Enabled {
		return nil, nil
	}
	for _, core := range []struct{ path, prefix string }{{c.Path, "sing-box version " + singbox.Version}, {c.XrayPath, "Xray " + xray.Version}} {
		if core.path == "" {
			continue
		}
		if err := validateCore(ctx, core.path, core.prefix); err != nil {
			return nil, err
		}
	}
	if policy == nil {
		policy, _ = netguard.New(nil)
	}
	return &Engine{config: c, policy: policy, verify: verify, list: list, gate: make(chan struct{}, 1)}, nil
}

func validateCore(ctx context.Context, path, prefix string) error {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return errors.New("external core executable is unavailable")
	}
	attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(attempt, path, "version")
	hideWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("cannot read external core version: %w", err)
	}
	if !strings.HasPrefix(string(output), prefix+"\n") && !strings.HasPrefix(string(output), prefix+"\r\n") && !strings.HasPrefix(string(output), prefix+" ") {
		return fmt.Errorf("external core must report %s", prefix)
	}
	return nil
}
func (e *Engine) Supports(p model.Proxy) bool {
	return e != nil && e.backend(p) != ""
}

func (e *Engine) backend(p model.Proxy) string {
	if e.config.Path != "" && singbox.Renderable(p) {
		return "sing-box"
	}
	if e.config.XrayPath != "" && xray.Renderable(p) {
		return "xray"
	}
	return ""
}

func (e *Engine) Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error) {
	if prepared, ok := ctx.Value(preparedCheckKey{}).(map[string]preparedCheck); ok {
		if result, found := prepared[model.ConfigHashOf(p)]; found {
			if result.err != nil {
				return nil, result.err
			}
			e.mu.Lock()
			if e.closed {
				e.mu.Unlock()
				return nil, proxydial.ErrEngineUnavailable
			}
			result.batch.refs++
			e.mu.Unlock()
			return e.connect(ctx, result.batch, result.user, target)
		}
	}
	select {
	case e.gate <- struct{}{}:
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: core preparation queue timed out", proxydial.ErrEngineUnavailable)
		}
		return nil, ctx.Err()
	}
	b, username, err := e.acquire(ctx, p)
	<-e.gate
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, netguard.ErrDNSUnavailable) {
			return nil, fmt.Errorf("%w: core preparation timed out", proxydial.ErrEngineUnavailable)
		}
		return nil, err
	}
	return e.connect(ctx, b, username, target)
}

func (e *Engine) connect(ctx context.Context, b *batch, username, target string) (net.Conn, error) {
	release := func() { e.mu.Lock(); b.refs--; e.mu.Unlock() }
	local, _ := netguard.New([]string{"127.0.0.1/32"})
	localCtx := netguard.WithPolicy(ctx, local)
	conn, err := proxydial.DialWith(localCtx, model.Proxy{Scheme: "socks5", Host: "127.0.0.1", Port: b.port, Username: username, Password: b.secret}, target, &net.Dialer{})
	if err != nil {
		release()
		select {
		case <-b.done:
			return nil, proxydial.ErrEngineUnavailable
		default:
		}
		return nil, err
	}
	return &trackedConn{Conn: conn, release: release}, nil
}
func (e *Engine) acquire(ctx context.Context, p model.Proxy) (*batch, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, "", fmt.Errorf("%w: core is stopped", proxydial.ErrEngineUnavailable)
	}
	key := model.ConfigHashOf(p)
	kind := e.backend(p)
	for _, b := range e.batches {
		select {
		case <-b.done:
			continue
		default:
		}
		if user, ok := b.nodes[key]; ok && time.Since(b.created) < 5*time.Minute {
			b.refs++
			return b, user, nil
		}
	}
	if len(e.batches) >= e.config.MaxProcesses {
		index := -1
		for i, b := range e.batches {
			if b.refs == 0 {
				index = i
				break
			}
		}
		if index < 0 {
			return nil, "", fmt.Errorf("%w: capacity is in use; retry after active tunnels close", proxydial.ErrEngineUnavailable)
		}
		stopBatch(e.batches[index])
		e.batches = append(e.batches[:index], e.batches[index+1:]...)
	}
	all := []model.Proxy{p}
	if candidates, ok := ctx.Value(checkCandidatesKey{}).([]model.Proxy); ok {
		all = append(all, candidates...)
	} else if e.list != nil {
		nodes, err := e.list(ctx)
		if err != nil {
			return nil, "", err
		}
		all = append(all, nodes...)
	}
	nodes := make([]model.Proxy, 0, e.config.BatchSize)
	seen := map[string]bool{}
	for _, node := range all {
		hash := model.ConfigHashOf(node)
		if hash != key {
			loaded := false
			for _, existing := range e.batches {
				if _, ok := existing.nodes[hash]; ok && time.Since(existing.created) < 5*time.Minute {
					loaded = true
					break
				}
			}
			if loaded {
				continue
			}
		}
		if seen[hash] || kind == "" || e.backend(node) != kind || proxydial.Forwardable(node) {
			continue
		}
		seen[hash] = true
		nodes = append(nodes, node)
		if len(nodes) == e.config.BatchSize {
			break
		}
	}
	if !seen[key] {
		return nil, "", proxydial.ErrUnsupported
	}
	b, err := e.start(ctx, nodes)
	for err != nil && len(nodes) > 1 && ctx.Err() == nil {
		nodes = nodes[:(len(nodes)+1)/2]
		b, err = e.start(ctx, nodes)
	}
	if err != nil {
		return nil, "", err
	}
	b.refs = 1
	e.batches = append(e.batches, b)
	return b, b.nodes[key], nil
}

func (e *Engine) start(ctx context.Context, nodes []model.Proxy) (*batch, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	secret := make([]byte, 24)
	if _, err = rand.Read(secret); err != nil {
		return nil, err
	}
	b := &batch{port: port, secret: hex.EncodeToString(secret), nodes: map[string]string{}, done: make(chan struct{}), created: time.Now()}
	users, rules, outbounds := []any{}, []any{}, []any{}
	kind := e.backend(nodes[0])
	for index, p := range nodes {
		hash := model.ConfigHashOf(p)
		if e.verify {
			p = proxydial.VerifiedProxy(p)
		}
		if deadline, ok := ctx.Deadline(); index > 0 && ok && time.Until(deadline) < 2*time.Second {
			break
		}
		tag := "node-" + strconv.Itoa(len(b.nodes))
		chain, err := singbox.Chain(p, tag)
		if kind == "xray" {
			var outbound map[string]any
			outbound, err = xray.Outbound(p)
			if err == nil {
				outbound["tag"] = tag
				chain = []map[string]any{outbound}
			}
		}
		if err != nil {
			return nil, err
		}
		valid := true
		for _, o := range chain {
			host := p.Host
			if server, ok := o["server"].(string); ok {
				host = server
			}
			lookupCtx, stop := context.WithTimeout(ctx, time.Second)
			ips, err := e.policy.Resolve(lookupCtx, host)
			stop()
			if err != nil {
				if index == 0 {
					return nil, err
				}
				valid = false
				break
			}
			if tls, ok := o["tls"].(map[string]any); ok {
				if _, has := tls["server_name"]; !has {
					tls["server_name"] = host
				}
			}
			if kind == "xray" {
				settings := o["settings"].(map[string]any)
				field := "vnext"
				if p.Scheme == model.SchemeTrojan {
					field = "servers"
				}
				settings[field].([]any)[0].(map[string]any)["address"] = ips[0].String()
			} else {
				o["server"] = ips[0].String()
			}
		}
		if !valid {
			continue
		}
		b.nodes[hash] = tag
		users = append(users, map[string]any{"username": tag, "password": b.secret})
		rules = append(rules, map[string]any{"auth_user": []string{tag}, "action": "route", "outbound": tag})
		for _, o := range chain {
			outbounds = append(outbounds, o)
		}
	}
	rules = append(rules, map[string]any{"action": "reject"})
	configuration := map[string]any{"log": map[string]any{"disabled": true}, "inbounds": []any{map[string]any{"type": "socks", "listen": "127.0.0.1", "listen_port": port, "users": users}}, "outbounds": outbounds, "route": map[string]any{"rules": rules}}
	path, args := e.config.Path, []string{"run", "-c", "stdin"}
	if kind == "xray" {
		accounts, routes := []any{}, []any{}
		for _, tag := range b.nodes {
			accounts = append(accounts, map[string]any{"user": tag, "pass": b.secret})
			routes = append(routes, map[string]any{"type": "field", "user": []string{tag}, "outboundTag": tag})
		}
		outbounds = append([]any{map[string]any{"protocol": "blackhole", "tag": "reject"}}, outbounds...)
		configuration = map[string]any{"log": map[string]any{"loglevel": "none"}, "inbounds": []any{map[string]any{"protocol": "socks", "listen": "127.0.0.1", "port": port, "settings": map[string]any{"auth": "password", "accounts": accounts, "udp": false}}}, "outbounds": outbounds, "routing": map[string]any{"rules": routes}}
		path, args = e.config.XrayPath, []string{"run", "-config", "stdin:", "-format", "json"}
	}
	raw, err := json.Marshal(configuration)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, args...)
	hideWindow(cmd)
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: start failed: %v", proxydial.ErrEngineUnavailable, err)
	}
	b.cmd = cmd
	go func() { cmd.Wait(); close(b.done) }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			stopBatch(b)
			return nil, ctx.Err()
		case <-b.done:
			return nil, fmt.Errorf("%w: exited during startup; verify supported node configuration", proxydial.ErrEngineUnavailable)
		case <-ticker.C:
			conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 50*time.Millisecond)
			if err == nil {
				conn.Close()
				return b, nil
			}
		}
	}
}
func stopBatch(b *batch) {
	if b.cmd != nil {
		b.cmd.Process.Kill()
		<-b.done
	}
}
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	for _, b := range e.batches {
		stopBatch(b)
	}
	e.batches = nil
	return nil
}

type trackedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *trackedConn) Close() error { err := c.Conn.Close(); c.once.Do(c.release); return err }
func (c *trackedConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return nil
}
