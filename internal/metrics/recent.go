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
