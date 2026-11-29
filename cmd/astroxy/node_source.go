package main

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type storeNodeSource struct {
	groups  *selection.Runtime
	engine  proxydial.OutboundEngine
	st      store.Store
	mu      sync.Mutex
	version uint64
	valid   bool
	nodes   []model.Proxy
}

func (s *storeNodeSource) SelectGroup(ctx context.Context, nodes []model.Proxy, id string) ([]model.Proxy, error) {
	if s.groups == nil {
		return nil, entry.ErrNoHealthy
	}
	return s.groups.Filter(ctx, nodes, id)
}

func (s *storeNodeSource) HealthyNodes(ctx context.Context) ([]model.Proxy, error) {
	if versioned, ok := s.st.(interface {
		ProxyVersion(context.Context) (uint64, error)
	}); ok {
		version, err := versioned.ProxyVersion(ctx)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if !s.valid || s.version != version {
			nodes, err := s.st.List(ctx, store.Filter{Status: "healthy"})
			if err != nil {
				s.mu.Unlock()
				return nil, err
			}
			eligible := nodes[:0]
			for _, p := range nodes {
				if s.eligible(p) {
					eligible = append(eligible, p)
				}
			}
			s.nodes, s.version, s.valid = eligible, version, true
		}
		nodes := s.nodes
		s.mu.Unlock()
		out := make([]model.Proxy, 0, len(nodes))
		for _, p := range nodes {
			// Health and TTL can expire without a database write.
			if p.CurrentStatus() == model.StatusHealthy {
				out = append(out, cloneEntryProxy(p))
			}
		}
		return out, nil
	}
	ps, err := s.st.List(ctx, store.Filter{Status: "healthy"})
	if err != nil {
		return nil, err
	}
	out := ps[:0]
	for _, p := range ps {
		if s.eligible(p) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *storeNodeSource) NodeByID(ctx context.Context, id string) (model.Proxy, error) {
	p, err := s.st.Get(ctx, id)
	if err != nil || !s.eligible(p) {
		return model.Proxy{}, entry.ErrNoHealthy
	}
	return p, nil
}

func entryEligible(p model.Proxy) bool {
	return p.Enabled && p.CurrentStatus() == model.StatusHealthy && forwardable(p)
}

func (s *storeNodeSource) eligible(p model.Proxy) bool {
	return p.Enabled && p.CurrentStatus() == model.StatusHealthy && (forwardable(p) || proxydial.SupportedBy(s.engine, p))
}

func cloneEntryProxy(p model.Proxy) model.Proxy {
	p.Relays = slices.Clone(p.Relays)
	for i, hop := range p.Relays {
		p.Relays[i].Transport = cloneEntryProxy(hop.Proxy()).Transport
	}
	p.Tags = slices.Clone(p.Tags)
	if p.Transport != nil {
		t := *p.Transport
		t.WSHeaders = maps.Clone(t.WSHeaders)
		t.ALPN = slices.Clone(t.ALPN)
		t.PluginOpts = cloneEntryOptions(t.PluginOpts)
		t.HTTPOpts = cloneEntryOptions(t.HTTPOpts)
		t.H2Opts = cloneEntryOptions(t.H2Opts)
		p.Transport = &t
	}
	return p
}

func cloneEntryOptions(opts map[string]any) map[string]any {
	if opts == nil {
		return nil
	}
	out := make(map[string]any, len(opts))
	for key, value := range opts {
		out[key] = cloneEntryValue(value)
	}
	return out
}

func cloneEntryValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneEntryOptions(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = cloneEntryValue(v[i])
		}
		return out
	default:
		return value
	}
}
