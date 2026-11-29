package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
)

func WithActiveLookup(lookup func(string) int) Option {
	return func(s *Scheduler) { s.activeLookup = lookup }
}

type CleanupStatus struct {
	LastRun   time.Time `json:"lastRun"`
	Removed   int       `json:"removed"`
	Protected int       `json:"protected"`
	Error     string    `json:"error,omitempty"`
}

func (s *Scheduler) CleanupStatus() CleanupStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cleanupStatus
}

func (s *Scheduler) runCleanup(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	status, err := s.cleanupUnavailable(ctx)
	if status.LastRun.IsZero() {
		return
	}
	if err != nil {
		status.Error = err.Error()
		s.publishLog("error", "automatic cleanup failed: "+err.Error())
	} else if status.Removed > 0 {
		s.publishLog("info", fmt.Sprintf("automatic cleanup removed %d repeatedly failing nodes; retained %d protected nodes", status.Removed, status.Protected))
	}
	s.mu.Lock()
	s.cleanupStatus = status
	s.mu.Unlock()
}

func (s *Scheduler) cleanupUnavailable(ctx context.Context) (CleanupStatus, error) {
	cfg, _ := s.configSnapshot()
	if !cfg.Cleanup.Enabled {
		return CleanupStatus{}, nil
	}
	status := CleanupStatus{LastRun: s.clock.Now()}
	if err := cfg.Cleanup.Validate(); err != nil {
		return status, err
	}
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	nodes, err := s.store.List(ctx, allFilter())
	if err != nil {
		return status, err
	}
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return status, err
	}
	manualSources := map[string]bool{}
	for _, src := range sources {
		if src.Type == "manual" {
			manualSources[src.ID] = true
		}
	}
	candidates := make([]model.Proxy, 0)
	for _, p := range nodes {
		if p.Alive || p.LastCheck.IsZero() || p.ProbeFailureSince.IsZero() ||
			p.ProbeFailureStreak < cfg.Cleanup.Failures ||
			p.LastCheck.Sub(p.ProbeFailureSince) < time.Duration(cfg.Cleanup.AfterS)*time.Second {
			continue
		}
		if p.CheckBlockReason() != "" || p.Retained || p.UserManaged || p.Source == "manual" || manualSources[p.SourceID] || !p.Enabled ||
			p.Status == model.StatusDisabled || p.Status == model.StatusBlacklisted && !p.AutoBlacklisted ||
			p.ActiveConnections > 0 || s.activeLookup != nil && s.activeLookup(p.ID) > 0 || !s.probeable(p) ||
			s.leaseLookup != nil && s.leaseLookup(p.EgressIP) > 0 {
			status.Protected++
			continue
		}
		candidates = append(candidates, p)
	}
	remote := &probe.Service{Store: s.store, Now: s.clock.Now, Parameters: cfg.ProbeParameters, OfflineCleanupGrace: time.Duration(cfg.Cleanup.OfflineGraceS) * time.Second}
	protected, err := remote.CleanupProtection(ctx, candidates)
	if err != nil {
		return status, err
	}
	out := candidates[:0]
	for _, p := range candidates {
		if protected[p.ID] {
			status.Protected++
			continue
		}
		out = append(out, p)
	}
	removed, err := s.store.RetireNodes(ctx, out, status.LastRun.Add(time.Duration(cfg.Cleanup.CooldownS)*time.Second), status.LastRun)
	status.Removed = len(removed)
	return status, err
}
