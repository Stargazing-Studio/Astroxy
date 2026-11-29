package checker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

type scenarioRunnerKey struct{}
type echoBaseline struct {
	once sync.Once
	done chan struct{}
	ip   string
}
type scenarioRunner struct {
	plans     []model.ScenarioTemplate
	policy    *netguard.Policy
	direct    *http.Client
	baselines map[string]*echoBaseline
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
}

func WithScenarios(plans []model.ScenarioTemplate, policy *netguard.Policy) Option {
	return func(c *Checker) { c.scenarios = slices.Clone(plans); c.scenarioPolicy = policy }
}
func (c *Checker) SetScenarios(plans []model.ScenarioTemplate) {
	c.timeoutMu.Lock()
	defer c.timeoutMu.Unlock()
	c.scenarios = slices.Clone(plans)
}

func newScenarioRunner(ctx context.Context, plans []model.ScenarioTemplate, policy *netguard.Policy) *scenarioRunner {
	if policy == nil {
		policy, _ = netguard.New(nil)
	}
	r := &scenarioRunner{plans: plans, policy: policy, baselines: map[string]*echoBaseline{}, direct: &http.Client{Transport: policy.Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	r.ctx, r.cancel = context.WithCancel(ctx)
	for _, p := range plans {
		if p.Kind == "request_echo" {
			r.baselines[p.URL] = &echoBaseline{done: make(chan struct{})}
		}
	}
	return r
}
func (r *scenarioRunner) close() { r.cancel(); r.wg.Wait(); r.direct.CloseIdleConnections() }

func (r *scenarioRunner) check(ctx context.Context, p *model.Proxy) {
	p.Scenarios = nil
	if model.ValidateScenarios(r.plans) != nil {
		return
	}
	for _, plan := range r.plans {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		result := model.ScenarioResult{Template: plan, State: "network_error", CheckedAt: start, ExpiresAt: start.Add(time.Duration(plan.TTLSeconds) * time.Second)}
		attempt, cancel := context.WithTimeout(ctx, time.Duration(plan.TimeoutSeconds)*time.Second)
		var baseline string
		if plan.Kind == "request_echo" {
			entry := r.baselines[plan.URL]
			entry.once.Do(func() {
				r.wg.Add(1)
				go func() {
					defer r.wg.Done()
					defer close(entry.done)
					baselineCtx, stop := context.WithTimeout(r.ctx, time.Duration(plan.TimeoutSeconds)*time.Second)
					defer stop()
					status, body, err := scenarioRequest(baselineCtx, r.direct, plan.URL)
					if err == nil && status == 200 {
						entry.ip, _, _ = parseRequestEcho(body)
					}
				}()
			})
			select {
			case <-entry.done:
				baseline = entry.ip
			case <-attempt.Done():
			}
		}
		client := r.proxyClient(*p)
		status, body, err := scenarioRequest(attempt, client, plan.URL)
		client.CloseIdleConnections()
		cancel()
		result.DurationMS = time.Since(start).Milliseconds()
		result.StatusCode = status
		if err != nil {
			result.Error = err.Error()
			if len(result.Error) > 1024 {
				result.Error = result.Error[:1024]
			}
		} else {
			result.State = scenarioState(plan, status, string(body))
			if plan.Kind == "request_echo" && status == 200 && (result.State == "reachable" || result.State == "success") {
				result.Anonymity = echoAnonymity(baseline, body)
				if result.Anonymity != model.AnonymityUnknown {
					result.State = "success"
					p.Anonymity = result.Anonymity
					p.AnonymityEvidence = "request-echo"
					p.AnonymityValidUntil = result.ExpiresAt
				} else {
					result.State = "unknown"
				}
			}
		}
		p.Scenarios = append(p.Scenarios, result)
	}
}

func (r *scenarioRunner) proxyClient(p model.Proxy) *http.Client {
	tr := &http.Transport{DisableKeepAlives: true, ForceAttemptHTTP2: false}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := r.policy.Resolve(ctx, host)
		if err != nil {
			return nil, err
		}
		return proxydial.DialContext(ctx, p, net.JoinHostPort(ips[0].String(), port))
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func scenarioRequest(ctx context.Context, client *http.Client, target string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
	if len(body) > 64*1024 {
		return resp.StatusCode, nil, fmt.Errorf("scenario response exceeds 64 KiB")
	}
	return resp.StatusCode, body, err
}

func scenarioState(plan model.ScenarioTemplate, status int, body string) string {
	if plan.RegionBlockedText != "" && strings.Contains(body, plan.RegionBlockedText) {
		return "region_restricted"
	}
	switch status {
	case 401:
		return "auth_required"
	case 403:
		return "access_denied"
	case 429:
		return "rate_limited"
	}
	if status >= 300 && status < 400 {
		return "redirect"
	}
	if status >= 200 && status < 300 {
		if plan.SuccessStatus == 0 && plan.SuccessText == "" {
			return "reachable"
		}
		if (plan.SuccessStatus == 0 || plan.SuccessStatus == status) && (plan.SuccessText == "" || strings.Contains(body, plan.SuccessText)) {
			return "success"
		}
		return "response_mismatch"
	}
	return "http_error"
}

func parseRequestEcho(body []byte) (string, map[string]string, bool) {
	var echo struct {
		Origin  string            `json:"origin"`
		Headers map[string]string `json:"headers"`
	}
	if json.Unmarshal(body, &echo) != nil || echo.Headers == nil {
		return "", nil, false
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(echo.Origin))
	if err != nil {
		return "", nil, false
	}
	headers := map[string]string{}
	for key, value := range echo.Headers {
		headers[strings.ToLower(key)] = value
	}
	return ip.Unmap().String(), headers, true
}

func echoAnonymity(baseline string, body []byte) string {
	if baseline == "" {
		return model.AnonymityUnknown
	}
	origin, headers, ok := parseRequestEcho(body)
	if !ok {
		return model.AnonymityUnknown
	}
	if origin == baseline {
		return model.AnonymityTransparent
	}
	proxyHeaders := false
	for _, key := range []string{"forwarded", "x-forwarded-for", "x-real-ip", "client-ip", "via", "proxy-connection"} {
		value, ok := headers[key]
		if !ok {
			continue
		}
		proxyHeaders = true
		for _, part := range strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || r == ';' || r == '=' || r == ' ' || r == '"' || r == '[' || r == ']'
		}) {
			if ip, err := netip.ParseAddr(part); err == nil && ip.Unmap().String() == baseline {
				return model.AnonymityTransparent
			}
		}
	}
	if proxyHeaders {
		return model.AnonymityAnonymous
	}
	return model.AnonymityElite
}
