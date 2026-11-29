package model

import (
	"math/bits"
	"time"
)

type ProbeStability struct {
	Times     [32]int64 `json:"times"`
	Successes uint32    `json:"successes"`
	Next      uint8     `json:"next"`
	Last      int64     `json:"last"`
}

type StabilitySummary struct {
	Samples     int        `json:"samples"`
	Successes   int        `json:"successes"`
	Transitions int        `json:"transitions"`
	Since       *time.Time `json:"since"`
	Until       *time.Time `json:"until"`
}

func (s *ProbeStability) Record(at time.Time, success bool) {
	stamp := at.UnixNano()
	if at.IsZero() || stamp <= s.Last {
		return
	}
	index := s.Next % 32
	s.Times[index] = stamp
	s.Successes &^= 1 << index
	if success {
		s.Successes |= 1 << index
	}
	s.Next = (index + 1) % 32
	s.Last = stamp
}

func (s *ProbeStability) Summary(now time.Time) StabilitySummary {
	var out StabilitySummary
	if s == nil {
		return out
	}
	var firstAt, lastAt time.Time
	cutoff := now.Add(-24 * time.Hour).UnixNano()
	last := false
	for offset := range 32 {
		index := (int(s.Next) + offset) % 32
		stamp := s.Times[index]
		if stamp <= cutoff || stamp > now.UnixNano() {
			continue
		}
		at := time.Unix(0, stamp)
		success := s.Successes&(1<<index) != 0
		if out.Samples == 0 {
			firstAt = at
		} else if last != success {
			out.Transitions++
		}
		last = success
		lastAt = at
		out.Samples++
		if success {
			out.Successes++
		}
	}
	if out.Samples > 0 {
		out.Since = &firstAt
		out.Until = &lastAt
	}
	return out
}

func (s *ProbeStability) Reliability(now time.Time) float64 {
	if s == nil {
		return 1
	}
	if s.Last <= now.Add(-24*time.Hour).UnixNano() {
		return 1
	}
	var mask uint32
	cutoff := now.Add(-24 * time.Hour).UnixNano()
	for i, stamp := range s.Times {
		if stamp > cutoff && stamp <= now.UnixNano() {
			mask |= 1 << i
		}
	}
	count := bits.OnesCount32(mask)
	if count < 4 {
		return 1
	}
	return float64(bits.OnesCount32(s.Successes&mask)+1) / float64(count+1)
}

func (p *Proxy) RecordStability(at time.Time, success bool) {
	var next ProbeStability
	if p.Stability != nil {
		next = *p.Stability
	}
	next.Record(at, success)
	p.Stability = &next
}
