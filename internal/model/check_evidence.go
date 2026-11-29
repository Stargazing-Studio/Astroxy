package model

import "strings"

// LatestCheckError recovers summaries lost by older source refreshes.
func (p Proxy) LatestCheckError() string {
	if p.LatestError != "" {
		return p.LatestError
	}
	if p.Alive || p.Observation == nil || !p.Observation.CheckedAt.Equal(p.LastCheck) {
		return ""
	}
	for _, step := range p.Observation.Steps {
		if step.Stage == "target" && step.State == "success" {
			return ""
		}
	}
	for i := len(p.Observation.Steps) - 1; i >= 0; i-- {
		s := p.Observation.Steps[i]
		if (s.Stage == "tcp" || s.Stage == "target") && s.State == "failed" && s.Error != "" {
			return s.Error
		}
	}
	return ""
}

func (p Proxy) CheckBlockReason() string {
	if p.Observation != nil && !p.Observation.CheckedAt.Before(p.LastCheck) && p.Observation.Skipped != "" {
		return p.Observation.Skipped
	}
	if !p.Alive && strings.Contains(p.LatestCheckError(), "outbound address is not permitted") {
		return "policy_blocked"
	}
	return ""
}

func (p Proxy) CheckBlockError() string {
	if p.Observation != nil && p.Observation.Skipped != "" && !p.Observation.CheckedAt.Before(p.LastCheck) {
		for _, step := range p.Observation.Steps {
			if step.State == "skipped" && step.Error != "" {
				return step.Error
			}
		}
	}
	return p.LatestCheckError()
}

// MergeSkippedCheck records the attempt without changing the last measured health.
func (p *Proxy) MergeSkippedCheck(checked Proxy) bool {
	if checked.Observation == nil || checked.CheckSkipped == "" || checked.Observation.CheckedAt.Before(p.LastCheck) ||
		p.Observation != nil && checked.Observation.CheckedAt.Before(p.Observation.CheckedAt) {
		return false
	}
	observation := *checked.Observation
	observation.Skipped = checked.CheckSkipped
	p.Observation = &observation
	return true
}
