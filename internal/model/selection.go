package model

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type SelectionSpec struct {
	Version      int      `json:"version" yaml:"version"`
	Countries    []string `json:"countries,omitempty" yaml:"countries,omitempty"`
	Regions      []string `json:"regions,omitempty" yaml:"regions,omitempty"`
	Protocols    []string `json:"protocols,omitempty" yaml:"protocols,omitempty"`
	QualityTypes []string `json:"qualityTypes,omitempty" yaml:"quality_types,omitempty"`
	SourceIDs    []string `json:"sourceIds,omitempty" yaml:"source_ids,omitempty"`
	Sources      []string `json:"sources,omitempty" yaml:"sources,omitempty"`
	Tiers        []string `json:"tiers,omitempty" yaml:"tiers,omitempty"`
	Capability   string   `json:"capability,omitempty" yaml:"capability,omitempty"`
	Tags         []string `json:"tags,omitempty" yaml:"tags,omitempty"`
	Scenarios    []string `json:"scenarios,omitempty" yaml:"scenarios,omitempty"`
	Statuses     []string `json:"statuses,omitempty" yaml:"statuses,omitempty"`
	MinQuality   int      `json:"minQuality,omitempty" yaml:"min_quality,omitempty"`
	MaxLatency   int      `json:"maxLatency,omitempty" yaml:"max_latency,omitempty"`
	Search       string   `json:"search,omitempty" yaml:"search,omitempty"`
	ProbeView    string   `json:"probeView,omitempty" yaml:"probe_view,omitempty"`
	Retained     *bool    `json:"retained,omitempty" yaml:"retained,omitempty"`
}

func (s SelectionSpec) Validate() error {
	if s.Version != 1 {
		return fmt.Errorf("selection version must be 1")
	}
	if s.MinQuality < 0 || s.MinQuality > 100 || s.MaxLatency < 0 || s.MaxLatency > 3600000 {
		return fmt.Errorf("invalid quality or latency bounds")
	}
	for _, values := range [][]string{s.Countries, s.Regions, s.Protocols, s.QualityTypes, s.SourceIDs, s.Sources, s.Tiers, s.Tags, s.Scenarios, s.Statuses} {
		if len(values) > 64 {
			return fmt.Errorf("at most 64 values per selection field")
		}
		for _, v := range values {
			if strings.TrimSpace(v) == "" || len(v) > 128 || strings.ContainsAny(v, "\x00\r\n") {
				return fmt.Errorf("invalid selection value")
			}
		}
	}
	if len(s.Search) > 200 || len(s.ProbeView) > 80 || strings.ContainsAny(s.ProbeView, "/\x00\r\n") {
		return fmt.Errorf("invalid search or probe view")
	}
	if s.Capability != "" && s.Capability != "probe" && s.Capability != "forward" && !slices.Contains([]string{"export:clash", "export:mihomo", "export:sing-box", "export:plain", "export:v2ray", "export:surge", "export:loon", "export:quantumult"}, s.Capability) {
		return fmt.Errorf("unknown capability")
	}
	for _, v := range s.Tiers {
		if !slices.Contains([]string{TierUltraFast, TierFast, TierMedium, TierSlow, TierAuto}, v) {
			return fmt.Errorf("unknown speed tier")
		}
	}
	for _, v := range s.Countries {
		if len(v) != 2 || v != strings.ToUpper(v) || v[0] < 'A' || v[0] > 'Z' || v[1] < 'A' || v[1] > 'Z' {
			return fmt.Errorf("countries must be uppercase two-letter codes")
		}
	}
	for _, v := range s.Protocols {
		if !slices.Contains([]string{SchemeHTTP, SchemeHTTPS, SchemeSocks4, SchemeSocks5, SchemeSS, SchemeVMess, SchemeVLESS, SchemeTrojan, SchemeAnyTLS, SchemeHysteria2, SchemeTUIC}, v) {
			return fmt.Errorf("unknown protocol %q", v)
		}
	}
	for _, v := range s.Statuses {
		if !slices.Contains([]string{"healthy", "pending", "unavailable", "disabled", "blacklisted"}, v) {
			return fmt.Errorf("unknown status %q", v)
		}
	}
	for _, v := range s.QualityTypes {
		if !slices.Contains([]string{"residential", "datacenter", "vpn", "tor", "proxy", "unknown"}, v) {
			return fmt.Errorf("unknown quality type %q", v)
		}
	}
	return nil
}

func (s SelectionSpec) Matches(p Proxy, now time.Time) bool {
	in := func(values []string, value string) bool { return len(values) == 0 || slices.Contains(values, value) }
	kind := p.IPQualityType
	if kind == "" {
		kind = "unknown"
	}
	if !in(s.Countries, strings.ToUpper(p.Country)) || !in(s.Regions, p.Region) || !in(s.Protocols, p.Scheme) || !in(s.QualityTypes, kind) || !in(s.Statuses, string(p.CurrentStatus())) {
		return false
	}
	if !in(s.Sources, p.Source) || !in(s.Tiers, SpeedTier(p.LatencyMs)) {
		return false
	}
	if s.MinQuality > 0 && (p.IPQualityStatus != "evaluated" || p.IPQualityScore < s.MinQuality) {
		return false
	}
	if s.MaxLatency > 0 && (p.LatencyMs <= 0 || p.LatencyMs > s.MaxLatency) {
		return false
	}
	if s.Retained != nil && *s.Retained != p.Retained {
		return false
	}
	if s.Search != "" && !strings.Contains(strings.ToLower(p.DisplayName()+" "+p.Host+" "+p.Source), strings.ToLower(s.Search)) {
		return false
	}
	if len(s.SourceIDs) > 0 {
		found := slices.Contains(s.SourceIDs, p.SourceID)
		for _, d := range p.DiscoverySources() {
			found = found || slices.Contains(s.SourceIDs, d.ID)
		}
		if !found {
			return false
		}
	}
	if len(s.Tags) > 0 {
		found := false
		for _, tag := range s.Tags {
			found = found || slices.Contains(p.Tags, tag)
		}
		if !found {
			return false
		}
	}
	if len(s.Scenarios) > 0 {
		found := false
		for _, name := range s.Scenarios {
			found = found || p.HasScenario(name, now)
		}
		if !found {
			return false
		}
	}
	return true
}
