package model

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

type ScenarioTemplate struct {
	Name              string `json:"name" yaml:"name"`
	URL               string `json:"url" yaml:"url"`
	Kind              string `json:"kind" yaml:"kind"`
	SuccessStatus     int    `json:"successStatus" yaml:"success_status"`
	SuccessText       string `json:"successText" yaml:"success_text"`
	RegionBlockedText string `json:"regionBlockedText" yaml:"region_blocked_text"`
	TimeoutSeconds    int    `json:"timeoutSeconds" yaml:"timeout_s"`
	TTLSeconds        int    `json:"ttlSeconds" yaml:"ttl_s"`
}

type ScenarioResult struct {
	Template   ScenarioTemplate `json:"template"`
	State      string           `json:"state"`
	StatusCode int              `json:"statusCode"`
	DurationMS int64            `json:"durationMs"`
	CheckedAt  time.Time        `json:"checkedAt"`
	ExpiresAt  time.Time        `json:"expiresAt"`
	Error      string           `json:"error,omitempty"`
	Anonymity  string           `json:"anonymity,omitempty"`
}

func ValidateScenarios(items []ScenarioTemplate) error {
	if len(items) > 4 {
		return fmt.Errorf("at most 4 scenarios are allowed")
	}
	seen := map[string]bool{}
	budget := 0
	for _, s := range items {
		if strings.TrimSpace(s.Name) == "" || len(s.Name) > 64 || seen[s.Name] {
			return fmt.Errorf("scenario names must be unique and 1–64 bytes")
		}
		seen[s.Name] = true
		u, err := url.Parse(s.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(s.URL) > 2048 || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("scenario URL must be HTTP(S) without credentials or fragments")
		}
		if s.Kind != "http" && s.Kind != "request_echo" {
			return fmt.Errorf("scenario kind must be http or request_echo")
		}
		if s.Kind == "request_echo" && u.Scheme != "https" {
			return fmt.Errorf("request echo requires HTTPS")
		}
		if s.SuccessStatus != 0 && (s.SuccessStatus < 200 || s.SuccessStatus > 299) {
			return fmt.Errorf("scenario success status must be 0 or 200–299")
		}
		if len(s.SuccessText) > 1024 || len(s.RegionBlockedText) > 1024 {
			return fmt.Errorf("scenario response text exceeds 1024 bytes")
		}
		if s.TimeoutSeconds < 1 || s.TimeoutSeconds > 15 || s.TTLSeconds < 60 || s.TTLSeconds > 86400 {
			return fmt.Errorf("scenario timeout must be 1–15s and TTL 60–86400s")
		}
		budget += s.TimeoutSeconds
	}
	if budget > 30 {
		return fmt.Errorf("scenario timeouts must total at most 30 seconds")
	}
	return nil
}

func (p *Proxy) ScenarioView(plans []ScenarioTemplate, now time.Time) {
	out := make([]ScenarioResult, len(p.Scenarios))
	copy(out, p.Scenarios)
	var anonymous *ScenarioResult
	for i := range out {
		valid := false
		for _, plan := range plans {
			if plan == out[i].Template {
				valid = true
				break
			}
		}
		if !valid {
			out[i].State = "stale"
		} else if out[i].State != "not_checked" && !now.Before(out[i].ExpiresAt) {
			out[i].State = "expired"
		} else if out[i].State == "success" && out[i].Template.Kind == "request_echo" && (out[i].Anonymity == AnonymityElite || out[i].Anonymity == AnonymityAnonymous || out[i].Anonymity == AnonymityTransparent) {
			if anonymous == nil || out[i].CheckedAt.After(anonymous.CheckedAt) {
				anonymous = &out[i]
			}
		}
	}
	for _, plan := range plans {
		found := false
		for _, result := range out {
			if result.Template.Name == plan.Name {
				found = true
				break
			}
		}
		if !found {
			out = append(out, ScenarioResult{Template: plan, State: "not_checked"})
		}
	}
	p.Scenarios = out
	if anonymous != nil {
		p.Anonymity, p.AnonymityEvidence, p.AnonymityValidUntil = anonymous.Anonymity, "request-echo", anonymous.ExpiresAt
	} else if !p.AnonymityValidUntil.IsZero() {
		p.Anonymity = AnonymityUnknown
		p.AnonymityEvidence = ""
	}
}

func (p Proxy) HasScenario(name string, now time.Time) bool {
	for _, r := range p.Scenarios {
		if r.Template.Name == name && r.State == "success" && now.Before(r.ExpiresAt) {
			return true
		}
	}
	return false
}
