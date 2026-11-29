package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/outboundengine"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

type WorkerConfig struct {
	ProxyDNS              string                `yaml:"proxy_dns,omitempty" json:"proxy_dns,omitempty"`
	Engine                outboundengine.Config `yaml:"engine" json:"engine"`
	AllowInsecureProxyTLS bool                  `yaml:"allow_insecure_proxy_tls,omitempty" json:"allow_insecure_proxy_tls,omitempty"`
	ProxyAllowedCIDRs     []string              `yaml:"proxy_allowed_cidrs,omitempty" json:"proxy_allowed_cidrs,omitempty"`
	FetchAllowedCIDRs     []string              `yaml:"fetch_allowed_cidrs,omitempty" json:"fetch_allowed_cidrs,omitempty"`
	Controller            string                `yaml:"controller" json:"controller"`
	ID                    string                `yaml:"id" json:"id"`
	Token                 string                `yaml:"token" json:"token"`
	SourceIPURLs          []string              `yaml:"source_ip_urls" json:"source_ip_urls,omitempty"`
}
type Worker struct {
	engine        *outboundengine.Engine
	engineNodes   []model.Proxy
	proxyPolicy   *netguard.Policy
	fetchPolicy   *netguard.Policy
	sourceClient  *http.Client
	Config        WorkerConfig
	Client        *http.Client
	Logf          func(string, ...any)
	didWork       bool
	bootstrapURLs []string
}
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("controller returned %d: %s", e.Status, e.Message)
}

func NewWorker(cfg WorkerConfig) (*Worker, error) {
	if err := cfg.Engine.Validate(); err != nil {
		return nil, err
	}
	proxyPolicy, err := netguard.NewWithDNS(cfg.ProxyAllowedCIDRs, cfg.ProxyDNS)
	if err != nil {
		return nil, err
	}
	fetchPolicy, err := netguard.New(cfg.FetchAllowedCIDRs)
	if err != nil {
		return nil, err
	}
	if err := validateController(cfg.Controller); err != nil {
		return nil, err
	}
	if len(cfg.ID) != 48 || len(cfg.Token) != 48 {
		return nil, errors.New("probe id and token must come from the controller")
	}
	if len(cfg.SourceIPURLs) == 0 {
		cfg.SourceIPURLs = []string{"https://www.cloudflare.com/cdn-cgi/trace", "https://api.ipify.org"}
	}
	if err := validateURLs("source_ip_urls", cfg.SourceIPURLs, 6); err != nil {
		return nil, err
	}
	cfg.Controller = strings.TrimRight(cfg.Controller, "/")
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, MaxIdleConnsPerHost: 4}
	return &Worker{Config: cfg, fetchPolicy: fetchPolicy, proxyPolicy: proxyPolicy, sourceClient: &http.Client{Transport: fetchPolicy.Transport(), Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, bootstrapURLs: append([]string(nil), cfg.SourceIPURLs...), Client: &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, Logf: func(string, ...any) {}}, nil
}
func (w *Worker) request(ctx context.Context, endpoint string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.Config.Controller+"/api/probe-worker/"+url.PathEscape(w.Config.ID)+"/"+endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.Config.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure)
		return &HTTPError{resp.StatusCode, failure.Error}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}
func (w *Worker) SourceIP(ctx context.Context) (string, error) {
	for _, endpoint := range w.Config.SourceIPURLs {
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		ip, err := func() (string, error) {
			req, err := http.NewRequestWithContext(attempt, http.MethodGet, endpoint, nil)
			if err != nil {
				return "", err
			}
			resp, err := w.sourceClient.Do(req)
			if err != nil {
				return "", err
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				return "", errors.New("IP echo failed")
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
			if err != nil {
				return "", err
			}
			body := strings.TrimSpace(string(raw))
			if ip, err := netip.ParseAddr(body); err == nil {
				return ip.Unmap().String(), nil
			}
			var data map[string]string
			if json.Unmarshal(raw, &data) == nil {
				body = data["ip"]
				if body == "" {
					body = data["origin"]
				}
			} else {
				for _, line := range strings.Split(body, "\n") {
					if strings.HasPrefix(line, "ip=") {
						body = strings.TrimSpace(strings.TrimPrefix(line, "ip="))
						break
					}
				}
			}
			ip, err := netip.ParseAddr(body)
			if err != nil {
				return "", err
			}
			return ip.Unmap().String(), nil
		}()
		cancel()
		if err == nil {
			return ip, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", errors.New("cannot determine this machine's source IP; check source_ip_urls")
}
func (w *Worker) heartbeat(ctx context.Context, ip string) error {
	return w.request(ctx, "heartbeat", map[string]string{"source_ip": ip}, nil)
}
func (w *Worker) Cycle(ctx context.Context) error {
	w.didWork = false
	var settings RuntimeSettings
	if err := w.request(ctx, "settings", nil, &settings); err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}
	w.Config.SourceIPURLs = w.bootstrapURLs
	if settings.SourceIPURLs != nil {
		w.Config.SourceIPURLs = settings.SourceIPURLs
		if len(w.Config.SourceIPURLs) == 0 {
			w.Config.SourceIPURLs = []string{"https://www.cloudflare.com/cdn-cgi/trace", "https://api.ipify.org"}
		}
	}
	sourceIP, err := w.SourceIP(ctx)
	if err != nil {
		return err
	}
	if err := w.heartbeat(ctx, sourceIP); err != nil {
		return err
	}
	var job Assignment
	if err := w.request(ctx, "claim", nil, &job); err != nil {
		return err
	}
	if len(job.Work) == 0 {
		return nil
	}
	w.didWork = true
	if job.SourceIP != sourceIP {
		return ErrSourceIP
	}
	if len(job.Work) > BatchSize || len(job.Parameters.Targets) == 0 {
		return errors.New("invalid assignment")
	}
	checkCtx, cancel := context.WithTimeout(ctx, job.Parameters.budget())
	defer cancel()
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-checkCtx.Done():
				return
			case <-ticker.C:
				if err := w.heartbeat(checkCtx, sourceIP); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-heartbeatDone }()
	if err := model.ValidateProbeTargets(job.Parameters.CheckTargets); err != nil {
		return err
	}
	if err := model.ValidateScenarios(job.Parameters.Scenarios); err != nil {
		return err
	}
	chk := checker.New(job.Parameters.concurrency(), job.Parameters.timeout(), job.Parameters.Targets[0], 64*1024, checker.WithTLSVerification(!w.Config.AllowInsecureProxyTLS), checker.WithTargets(job.Parameters.CheckTargets), checker.WithScenarios(job.Parameters.Scenarios, w.fetchPolicy), checker.WithEndpointPolicy(w.proxyPolicy), checker.WithSpeedtestFallbacks(job.Parameters.Targets[1:]), checker.WithEchoURLs(job.Parameters.EchoURLs))
	nodes := []model.Proxy{}
	results := []Measurement{}
	for _, work := range job.Work {
		if work.Node == nil {
			results = append(results, Measurement{NodeID: work.Ref.ID, ConfigHash: work.Ref.Hash, Skipped: work.Skip})
			continue
		}
		p := *work.Node
		if !proxydial.Probeable(p) && (w.engine == nil || !w.engine.Supports(p)) {
			results = append(results, Measurement{NodeID: work.Ref.ID, ConfigHash: work.Ref.Hash, Skipped: "unsupported"})
			continue
		}
		p.Alive = false
		p.LatestError = ""
		p.EgressIP = ""
		nodes = append(nodes, p)
	}
	w.engineNodes = nodes
	if w.engine != nil {
		checker.WithEngine(w.engine)(chk)
	}
	checked := chk.Check(checkCtx, nodes)
	if checkCtx.Err() != nil {
		return checkCtx.Err()
	}
	for _, p := range checked {
		if p.CheckSkipped != "" {
			results = append(results, Measurement{NodeID: p.ID, ConfigHash: model.ConfigHashOf(p), Skipped: p.CheckSkipped, Observation: p.Observation, Error: p.CheckBlockError()})
			continue
		}
		errorText := p.LatestError
		if len(errorText) > 2048 {
			errorText = errorText[:2048]
		}
		results = append(results, Measurement{NodeID: p.ID, ConfigHash: model.ConfigHashOf(p), Alive: p.Alive, Observation: p.Observation, Scenarios: p.Scenarios, LatencyMs: p.LatencyMs, EgressIP: p.EgressIP, Error: errorText})
	}
	after, err := w.SourceIP(checkCtx)
	if err != nil {
		return err
	}
	if after != sourceIP {
		_ = w.heartbeat(checkCtx, after)
		return ErrSourceIP
	}
	report := Report{RunID: job.RunID, LeaseID: job.LeaseID, SourceIP: sourceIP, Results: results}
	for attempt := 0; attempt < 3; attempt++ {
		err = w.request(checkCtx, "report", report, nil)
		if err == nil {
			w.Logf("reported %d results from %s", len(results), sourceIP)
			return nil
		}
		var status *HTTPError
		if errors.As(err, &status) && status.Status < 500 {
			return err
		}
		if !pause(checkCtx, time.Second) {
			return checkCtx.Err()
		}
	}
	return err
}
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func (w *Worker) Run(ctx context.Context) error {
	defer w.proxyPolicy.CloseIdleConnections()
	if w.Config.Engine.Enabled {
		engine, err := outboundengine.New(ctx, w.Config.Engine, w.proxyPolicy, !w.Config.AllowInsecureProxyTLS, func(context.Context) ([]model.Proxy, error) { return w.engineNodes, nil })
		if err != nil {
			return err
		}
		w.engine = engine
		defer engine.Close()
	}
	defer w.Client.CloseIdleConnections()
	defer w.sourceClient.CloseIdleConnections()
	for ctx.Err() == nil {
		delay := 15 * time.Second
		if err := w.Cycle(ctx); err != nil {
			if ctx.Err() != nil {
				break
			}
			var status *HTTPError
			if errors.As(err, &status) && status.Status == 401 {
				return err
			}
			w.Logf("probe retry: %v", err)
			delay = 10 * time.Second
		} else if w.didWork {
			continue
		}
		if !pause(ctx, delay) {
			break
		}
	}
	return ctx.Err()
}
