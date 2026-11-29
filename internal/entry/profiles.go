package entry

import (
	"context"
	"errors"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
)

type profileSource struct {
	source  NodeSource
	profile config.ListenerProfile
	plans   func() []model.ScenarioTemplate
}

func (s profileSource) HealthyNodes(ctx context.Context) ([]model.Proxy, error) {
	if s.source == nil {
		return nil, ErrNoHealthy
	}
	ps, err := s.source.HealthyNodes(ctx)
	if err != nil {
		return nil, err
	}
	if s.profile.SmartGroupID != "" {
		resolver, ok := s.source.(interface {
			SelectGroup(context.Context, []model.Proxy, string) ([]model.Proxy, error)
		})
		if !ok {
			return nil, ErrNoHealthy
		}
		ps, err = resolver.SelectGroup(ctx, ps, s.profile.SmartGroupID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		if s.plans != nil {
			p.ScenarioView(s.plans(), time.Now())
		}
		if s.profile.Matches(p) {
			out = append(out, p)
		}
	}
	return out, err
}

func (s profileSource) NodeByID(ctx context.Context, id string) (model.Proxy, error) {
	if s.source == nil {
		return model.Proxy{}, ErrNoHealthy
	}
	p, err := s.source.NodeByID(ctx, id)
	if err == nil && s.profile.SmartGroupID != "" {
		// Use the complete cached pool so a single sticky lookup cannot seed a partial group.
		candidates, selectErr := s.HealthyNodes(ctx)
		if selectErr != nil {
			return model.Proxy{}, selectErr
		}
		for _, candidate := range candidates {
			if candidate.ID == id {
				return candidate, nil
			}
		}
		return model.Proxy{}, ErrNoHealthy
	}
	if s.plans != nil {
		p.ScenarioView(s.plans(), time.Now())
	}
	if err != nil || !s.profile.Matches(p) {
		return model.Proxy{}, ErrNoHealthy
	}
	return p, nil
}

func (s *Service) buildProfiles(cfg Config, opts []Option) {
	validation := config.EntryConfig{HTTPPort: cfg.HTTPPort, SOCKSPort: cfg.SOCKSPort, EnableMultiPort: cfg.EnableMultiPort, PortRangeStart: cfg.PortRangeStart, PortRangeEnd: cfg.PortRangeEnd, Profiles: cfg.Profiles}
	if err := validation.ValidateProfiles(); err != nil {
		s.profileErr = err
		return
	}
	for _, p := range config.CloneListenerProfiles(cfg.Profiles) {
		childCfg := cfg
		childCfg.Profiles = nil
		childCfg.HTTPPort, childCfg.SOCKSPort = 0, 0
		childCfg.EnableMultiPort = true
		childCfg.PortRangeStart, childCfg.PortRangeEnd = p.PortStart, p.PortEnd
		childCfg.BindAddress = p.BindAddress
		if childCfg.BindAddress == "" {
			childCfg.BindAddress = "127.0.0.1"
		}
		childCfg.AllowLan = true
		childCfg.AuthToken = ""
		childCfg.APIKeys = make([]APIKey, 0, len(p.APIKeys))
		for _, key := range p.APIKeys {
			childCfg.APIKeys = append(childCfg.APIKeys, APIKey{ID: key.ClientID(p.Name), Name: key.Name, Key: key.Key, KeyHash: key.KeyHash, Policy: key.Policy})
		}
		childCfg.Strategy = p.Strategy
		childCfg.DynamicRouting, childCfg.MaxDynamicSessions = p.DynamicRouting, p.MaxDynamicSessions
		childCfg.Sticky = StickyConfig{Enabled: p.StickyEnabled, TTLSeconds: p.StickyTTLSeconds, LoadBalanceStrategy: cfg.Sticky.LoadBalanceStrategy}
		childCfg.Rules = p.Rules
		childOpts := append([]Option(nil), opts...)
		childOpts = append(childOpts, func(child *Service) { child.sticky = sticky.NewLeaseTable(); child.leaseStore = nil })
		if s.leaseStore != nil {
			namespaced, ok := s.leaseStore.(interface {
				Scoped(string) sticky.LeaseStore
			})
			if !ok {
				s.profileErr = errors.New("entry: configured lease store cannot isolate listener profiles")
				return
			}
			scope := p.ID
			if scope == "" {
				scope = p.Name
			}
			leaseStore := namespaced.Scoped(scope)
			if migrator, ok := s.leaseStore.(interface {
				ScopedIdentity(string, string) (sticky.LeaseStore, error)
			}); ok && p.ID != "" {
				legacy := p.LegacyScope
				if p.ID == "" {
					legacy = p.Name
				}
				var err error
				leaseStore, err = migrator.ScopedIdentity(p.ProfileID(), legacy)
				if err != nil {
					s.profileErr = err
					return
				}
			}
			childOpts = append(childOpts, WithLeaseStore(leaseStore))
		}
		child := New(childCfg, profileSource{source: s.source, profile: p, plans: func() []model.ScenarioTemplate { return s.snapshotConfig().Scenarios }}, childOpts...)
		child.profileName = p.Name
		child.profileID = p.ProfileID()
		s.profiles = append(s.profiles, child)
	}
}

func (s *Service) updateProfileDefaults(cfg Config) {
	for _, child := range s.profiles {
		frozen := child.snapshotConfig()
		updated := cfg
		updated.Profiles = nil
		updated.BindAddress, updated.AllowLan = frozen.BindAddress, frozen.AllowLan
		updated.HTTPPort, updated.SOCKSPort = 0, 0
		updated.EnableMultiPort = true
		updated.PortRangeStart, updated.PortRangeEnd = frozen.PortRangeStart, frozen.PortRangeEnd
		updated.Strategy = frozen.Strategy
		updated.DynamicRouting, updated.MaxDynamicSessions = frozen.DynamicRouting, frozen.MaxDynamicSessions
		updated.Sticky = frozen.Sticky
		updated.APIKeys, updated.AuthToken = frozen.APIKeys, frozen.AuthToken
		updated.Rules = frozen.Rules
		child.UpdateConfig(updated)
	}
}

type combinedLeaseStats struct{ service *Service }

func (s combinedLeaseStats) Count(ip string) int64 {
	n := s.service.sticky.Stats().Count(ip)
	for _, child := range s.service.profiles {
		n += child.sticky.Stats().Count(ip)
	}
	return n
}

func (s profileSource) SelectGroup(ctx context.Context, nodes []model.Proxy, id string) ([]model.Proxy, error) {
	if resolver, ok := s.source.(interface {
		SelectGroup(context.Context, []model.Proxy, string) ([]model.Proxy, error)
	}); ok {
		return resolver.SelectGroup(ctx, nodes, id)
	}
	return nil, ErrNoHealthy
}

func (s *Service) UpdateProfileClients(profile string, keys []config.APIKeyConfig) bool {
	child, ok := s.profileService(profile)
	if !ok {
		return false
	}
	out := make([]APIKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, APIKey{ID: k.ClientID(child.profileName), Name: k.Name, Key: k.Key, KeyHash: k.KeyHash, Policy: k.Policy})
	}
	child.UpdateAPIKeys(out)
	return true
}
