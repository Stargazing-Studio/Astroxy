package metrics

import "time"

const outcomeMinutes = 15

type outcomeBucket struct {
	minute  int64
	success int64
	failure int64
}

type RecentOutcomes struct {
	Since   time.Time `json:"since"`
	Until   time.Time `json:"until"`
	Success int64     `json:"success"`
	Failure int64     `json:"failure"`
}

func (m *Metrics) recordRecent(s *nodeStats, success bool) {
	minute := m.now().Unix() / 60
	index := (minute%outcomeMinutes + outcomeMinutes) % outcomeMinutes
	s.outcomeMu.Lock()
	defer s.outcomeMu.Unlock()
	value := 0.0
	if success {
		value = 1
	}
	if s.reliabilitySamples == 0 || m.now().Sub(s.reliabilityAt) > 15*time.Minute {
		s.reliability = value
		s.reliabilitySamples = 1
	} else {
		s.reliability = 0.2*value + 0.8*s.reliability
		s.reliabilitySamples++
	}
	s.reliabilityAt = m.now()
	b := &s.outcomes[index]
	if b.minute != minute {
		*b = outcomeBucket{minute: minute}
	}
	if success {
		b.success++
	} else {
		b.failure++
	}
}

func (m *Metrics) ForwardReliability(id string) float64 {
	m.mu.Lock()
	s := m.node[id]
	m.mu.Unlock()
	if s == nil {
		return 1
	}
	s.outcomeMu.Lock()
	defer s.outcomeMu.Unlock()
	if s.reliabilitySamples < 4 || m.now().Sub(s.reliabilityAt) > 15*time.Minute {
		return 1
	}
	return 0.1 + 0.9*s.reliability
}

// RecentForward reports the current minute and the preceding fourteen minutes.
func (m *Metrics) RecentForward(id string) RecentOutcomes {
	now := m.now()
	minute := now.Unix() / 60
	out := RecentOutcomes{Since: time.Unix((minute-outcomeMinutes+1)*60, 0), Until: now}
	m.mu.Lock()
	s := m.node[id]
	m.mu.Unlock()
	if s == nil {
		out.Since = now
		return out
	}
	if s.observedSince.After(out.Since) {
		out.Since = s.observedSince
	}
	s.outcomeMu.Lock()
	defer s.outcomeMu.Unlock()
	for _, b := range s.outcomes {
		if b.minute <= minute && b.minute > minute-outcomeMinutes {
			out.Success += b.success
			out.Failure += b.failure
		}
	}
	return out
}
