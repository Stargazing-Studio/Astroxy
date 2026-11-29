package model

import (
	"fmt"
	"net/url"
)

type ProbeTarget struct {
	URL          string `json:"url" yaml:"url"`
	Status       int    `json:"status" yaml:"status"`
	BodyContains string `json:"bodyContains" yaml:"body_contains"`
}

func ValidateProbeTargets(targets []ProbeTarget) error {
	if len(targets) > 6 {
		return fmt.Errorf("at most 6 probe targets are allowed")
	}
	seen := map[string]bool{}
	for _, target := range targets {
		u, err := url.Parse(target.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" || len(target.URL) > 2048 {
			return fmt.Errorf("probe target must be an HTTP(S) URL without credentials or fragments")
		}
		if seen[target.URL] {
			return fmt.Errorf("duplicate probe target %q", target.URL)
		}
		seen[target.URL] = true
		if target.Status != 0 && (target.Status < 200 || target.Status > 299) {
			return fmt.Errorf("expected probe status must be 200–299, or 0 for any successful status")
		}
		if len(target.BodyContains) > 4096 {
			return fmt.Errorf("expected response text must not exceed 4096 bytes")
		}
		if target.BodyContains != "" && target.Status == 204 {
			return fmt.Errorf("204 responses cannot have expected body text")
		}
		if u.Path == "/generate_204" && (target.BodyContains != "" || target.Status != 0 && target.Status != 204) {
			return fmt.Errorf("generate_204 targets require an empty 204 response")
		}
	}
	return nil
}
