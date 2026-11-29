package model

import "time"

type ProbeStep struct {
	Stage      string `json:"stage"`
	Target     string `json:"target,omitempty"`
	State      string `json:"state"`
	DurationMS int64  `json:"durationMs"`
	TimeoutMS  int64  `json:"timeoutMs,omitempty"`
	Error      string `json:"error,omitempty"`
}

type ProbeObservation struct {
	Skipped    string      `json:"skipped,omitempty"`
	CheckedAt  time.Time   `json:"checkedAt"`
	DurationMS int64       `json:"durationMs"`
	Steps      []ProbeStep `json:"steps"`
}
