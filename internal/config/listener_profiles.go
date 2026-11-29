package config

import (
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

type ListenerProfile struct {
	ID                 string         `json:"id,omitempty" yaml:"id,omitempty"`
	LegacyScope        string         `json:"-" yaml:"legacy_scope,omitempty"`
	SmartGroupID       string         `json:"smartGroupId,omitempty" yaml:"smart_group_id,omitempty"`
	Name               string         `json:"name" yaml:"name"`
	BindAddress        string         `json:"bindAddress" yaml:"bind_address"`
	PortStart          int            `json:"portStart" yaml:"port_start"`
	PortEnd            int            `json:"portEnd" yaml:"port_end"`
	Countries          []string       `json:"countries" yaml:"countries"`
	QualityTypes       []string       `json:"qualityTypes" yaml:"quality_types"`
	MinQuality         int            `json:"minQuality" yaml:"min_quality"`
	Tags               []string       `json:"tags" yaml:"tags"`
	Strategy           string         `json:"strategy" yaml:"strategy"`
	StickyEnabled      bool           `json:"stickyEnabled" yaml:"sticky_enabled"`
	StickyTTLSeconds   int            `json:"stickyTTLSeconds" yaml:"sticky_ttl_seconds"`
	DynamicRouting     bool           `json:"dynamicRouting" yaml:"dynamic_routing"`
	MaxDynamicSessions int            `json:"maxDynamicSessions" yaml:"max_dynamic_sessions"`
	APIKeys            []APIKeyConfig `json:"apiKeys" yaml:"api_keys"`
	Rules              []RuleConfig   `json:"rules" yaml:"rules"`
}

func (p ListenerProfile) Matches(node model.Proxy) bool {
	if !(model.SelectionSpec{Version: 1, Countries: p.Countries, QualityTypes: p.QualityTypes, MinQuality: p.MinQuality}).Matches(node, time.Now()) {
		return false
	}
	for _, tag := range p.Tags {
		if name, ok := strings.CutPrefix(tag, "scenario:"); ok {
			if !node.HasScenario(name, time.Now()) {
				return false
			}
			continue
		}
		if !slices.Contains(node.Tags, tag) {
			return false
		}
	}
	return true
}

func CloneListenerProfiles(profiles []ListenerProfile) []ListenerProfile {
	out := slices.Clone(profiles)
	for i := range out {
		out[i].Countries = slices.Clone(out[i].Countries)
		out[i].QualityTypes = slices.Clone(out[i].QualityTypes)
		out[i].Tags = slices.Clone(out[i].Tags)
		out[i].APIKeys = slices.Clone(out[i].APIKeys)
		out[i].Rules = slices.Clone(out[i].Rules)
	}
	return out
}

func EqualListenerProfiles(a, b []ListenerProfile) bool {
	return slices.EqualFunc(a, b, func(x, y ListenerProfile) bool {
		return x.ProfileID() == y.ProfileID() && x.SmartGroupID == y.SmartGroupID && x.Name == y.Name && x.BindAddress == y.BindAddress && x.PortStart == y.PortStart && x.PortEnd == y.PortEnd && x.MinQuality == y.MinQuality && x.Strategy == y.Strategy && x.StickyEnabled == y.StickyEnabled && x.StickyTTLSeconds == y.StickyTTLSeconds && x.DynamicRouting == y.DynamicRouting && x.MaxDynamicSessions == y.MaxDynamicSessions && slices.Equal(x.Countries, y.Countries) && slices.Equal(x.QualityTypes, y.QualityTypes) && slices.Equal(x.Tags, y.Tags) && reflect.DeepEqual(x.APIKeys, y.APIKeys) && slices.Equal(x.Rules, y.Rules)
	})
}

func (entry EntryConfig) ValidateProfiles() error {
	if len(entry.Profiles) == 0 {
		return nil
	}
	if len(entry.Profiles) > 32 {
		return fmt.Errorf("at most 32 listener profiles are allowed")
	}
	ports := map[int]bool{}
	for _, p := range []int{entry.HTTPPort, entry.SOCKSPort} {
		if p > 0 {
			ports[p] = true
		}
	}
	names := map[string]bool{}
	ids := map[string]bool{}
	count := 0
	for _, p := range entry.Profiles {
		if p.ID != "" {
			if ids[p.ID] || len(p.ID) > 128 || strings.ContainsAny(p.ID, "\x00\r\n") {
				return fmt.Errorf("listener profile ID must be unique")
			}
			ids[p.ID] = true
		}
		if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Name) != p.Name || strings.ContainsAny(p.Name, "\x00\r\n") || len(p.Name) > 80 || names[p.Name] {
			return fmt.Errorf("listener profile name must be unique and 1–80 bytes")
		}
		names[p.Name] = true
		if p.BindAddress != "" && net.ParseIP(p.BindAddress) == nil {
			return fmt.Errorf("listener %s: bindAddress must be an IP address", p.Name)
		}
		if p.PortStart < 1 || p.PortEnd < p.PortStart || p.PortEnd > 65535 {
			return fmt.Errorf("listener %s: ports must satisfy 1 <= start <= end <= 65535", p.Name)
		}
		count += p.PortEnd - p.PortStart + 1
		if count > 256 {
			return fmt.Errorf("listener profiles may open at most 256 ports")
		}
		for port := p.PortStart; port <= p.PortEnd; port++ {
			if ports[port] || (entry.EnableMultiPort && port >= entry.PortRangeStart && port <= entry.PortRangeEnd) {
				return fmt.Errorf("listener port %d overlaps another listener", port)
			}
			ports[port] = true
		}
		if p.MinQuality < 0 || p.MinQuality > 100 {
			return fmt.Errorf("listener %s: minQuality must be 0–100", p.Name)
		}
		if p.StickyEnabled && (p.StickyTTLSeconds < 1 || p.StickyTTLSeconds > 86400) {
			return fmt.Errorf("listener %s: sticky TTL must be 1–86400 seconds", p.Name)
		}
		if p.DynamicRouting && (p.MaxDynamicSessions < 1 || p.MaxDynamicSessions > 10000) {
			return fmt.Errorf("listener %s: maxDynamicSessions must be 1–10000", p.Name)
		}
		if len(p.Countries) > 250 || len(p.Tags) > 32 || len(p.QualityTypes) > 8 {
			return fmt.Errorf("listener %s: too many filters", p.Name)
		}
		for _, cc := range p.Countries {
			if len(cc) != 2 || cc != strings.ToUpper(cc) || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
				return fmt.Errorf("listener %s: countries must use uppercase ISO codes", p.Name)
			}
		}
		for _, tag := range p.Tags {
			if strings.TrimSpace(tag) == "" || len(tag) > 128 {
				return fmt.Errorf("listener %s: invalid tag", p.Name)
			}
		}
		for _, quality := range p.QualityTypes {
			if !slices.Contains([]string{"residential", "datacenter", "vpn", "tor", "proxy", "unknown"}, quality) {
				return fmt.Errorf("listener %s: invalid quality type", p.Name)
			}
		}
		if !slices.Contains([]string{"", "round-robin", "random", "least-latency", "least-connections", "weighted"}, p.Strategy) {
			return fmt.Errorf("listener %s: invalid strategy", p.Name)
		}
		if len(p.APIKeys) == 0 || len(p.APIKeys) > 64 {
			return fmt.Errorf("listener %s: configure 1–64 client keys", p.Name)
		}
		keys := map[string]bool{}
		for _, key := range p.APIKeys {
			if err := key.Policy.Validate(); err != nil {
				return fmt.Errorf("listener %s: %w", p.Name, err)
			}
			if strings.TrimSpace(key.Name) == "" || key.Name != strings.TrimSpace(key.Name) || len(key.Name) > 255 || key.ValidateCredential() != nil || len(key.Key) > 255 || strings.ContainsAny(key.Key, "\r\n\x00") || keys[key.Name] {
				return fmt.Errorf("listener %s: client keys need unique names and nonempty secrets", p.Name)
			}
			keys[key.Name] = true
		}
		if len(p.Rules) > 256 {
			return fmt.Errorf("listener %s: at most 256 rules", p.Name)
		}
		for _, rule := range p.Rules {
			if strings.TrimSpace(rule.Match) == "" || !slices.Contains([]string{"", "proxy", "direct", "reject"}, rule.Action) {
				return fmt.Errorf("listener %s: invalid domain rule", p.Name)
			}
		}
	}
	return nil
}
