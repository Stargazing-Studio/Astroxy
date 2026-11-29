package probe

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func validateController(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || len(raw) > 2048 || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("controller must be an absolute URL without credentials or query")
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (ip.IsLoopback() || u.Hostname() == "localhost")) {
		return errors.New("use HTTPS for a remote controller")
	}
	return nil
}

func validateURLs(name string, values []string, limit int) error {
	if len(values) > limit {
		return fmt.Errorf("%s accepts at most %d URLs", name, limit)
	}
	for _, raw := range values {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 2048 || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("%s must contain HTTP(S) URLs without credentials or fragments", name)
		}
	}
	return nil
}

func (s *Service) parameters(a Agent) Parameters {
	p := s.Parameters
	if a.Scenarios != nil {
		p.Scenarios = slices.Clone(a.Scenarios)
	}
	if len(a.Targets) > 0 {
		p.Targets = slices.Clone(a.Targets)
		p.CheckTargets = nil
	}
	if len(a.CheckTargets) > 0 {
		p.CheckTargets = slices.Clone(a.CheckTargets)
	}
	if len(p.CheckTargets) > 0 {
		p.Targets = make([]string, len(p.CheckTargets))
		for i, target := range p.CheckTargets {
			p.Targets[i] = target.URL
		}
	}
	if a.EchoURLs != nil {
		p.EchoURLs = slices.Clone(a.EchoURLs)
	}
	p.TimeoutS = a.TimeoutS
	p.Concurrency = a.Concurrency
	return p
}

func (p Parameters) timeout() int {
	if p.TimeoutS > 0 {
		return p.TimeoutS
	}
	return 5
}
func (p Parameters) concurrency() int {
	if p.Concurrency > 0 {
		return p.Concurrency
	}
	return BatchSize
}
func (p Parameters) budget() time.Duration {
	extra := 0
	for _, scenario := range p.Scenarios {
		extra += scenario.TimeoutSeconds
	}
	return max(2*time.Minute, time.Duration(30+extra+p.timeout()*(len(p.Targets)+len(p.EchoURLs)+2))*time.Second)
}
func (p Parameters) Equivalent(other Parameters) bool {
	return slices.Equal(p.Scenarios, other.Scenarios) && slices.Equal(p.Targets, other.Targets) && slices.Equal(p.EchoURLs, other.EchoURLs) && slices.Equal(p.CheckTargets, other.CheckTargets) && p.timeout() == other.timeout()
}

type RuntimeSettings struct {
	Enabled      bool     `json:"enabled"`
	SourceIPURLs []string `json:"source_ip_urls"`
}

func (s *Service) Settings(ctx context.Context, id, token string) (RuntimeSettings, error) {
	var settings RuntimeSettings
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		a, err := s.credential(tx, id, token)
		if err != nil {
			return err
		}
		settings.SourceIPURLs = slices.Clone(a.Agent.SourceIPURLs)
		settings.Enabled = a.Agent.Enabled
		return nil
	})
	return settings, err
}

func (a Agent) Deployment(token string) WorkerConfig {
	return WorkerConfig{Controller: a.Controller, ID: a.ID, Token: token, SourceIPURLs: slices.Clone(a.SourceIPURLs)}
}

func (s *Service) ScenarioNames(ctx context.Context, id string) ([]string, error) {
	names := []string{}
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		var a identity
		if err := read(tx, "agent/"+id, &a); err != nil {
			return err
		}
		for _, plan := range s.parameters(a.Agent).Scenarios {
			names = append(names, plan.Name)
		}
		return nil
	})
	return names, err
}
