package scheduler

type CheckStatus struct {
	JobID     string `json:"job_id"`
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	Healthy   int    `json:"healthy"`
	Unhealthy int    `json:"unhealthy"`
	Running   bool   `json:"running"`
	Err       string `json:"err,omitempty"`
}

// CheckJob retains the latest terminal result so polling can recover a missed event.
func (s *Scheduler) CheckJob(id string) (CheckStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastCheck.JobID == id && id != "" {
		return s.lastCheck, true
	}
	if id == "" || s.activeJob != id {
		return CheckStatus{}, false
	}
	s.progMu.Lock()
	defer s.progMu.Unlock()
	return CheckStatus{JobID: id, Done: s.progDone, Total: s.progTotal, Healthy: s.progAlive, Unhealthy: s.progUnhealthy, Running: true}, true
}
