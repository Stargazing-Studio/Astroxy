package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type sourceRefreshJob struct {
	id   string
	done chan struct{}
	err  error
}

func (s *Scheduler) fetchLoop(ctx context.Context) {
	if s.sourceMgr == nil || s.sourceStore == nil {
		s.intervalLoop(ctx, intervalFetch, func() { _ = s.runFetch(ctx) })
		return
	}
	s.mu.Lock()
	started := s.startedAt
	s.mu.Unlock()
	for ctx.Err() == nil {
		cfg, changed := s.configSnapshot()
		var ticks <-chan time.Time
		var ticker Ticker
		if !cfg.DisableFetch {
			due, delay, err := s.sourceSchedule(ctx, started, cfg.FetchInterval)
			if err != nil {
				s.logger.Warnf("source schedule: %v", err)
				delay = time.Second
			} else if len(due) > 0 {
				for _, src := range due {
					job, owner, err := s.beginSourceRefresh(ctx, src.ID)
					if err != nil {
						return
					}
					if owner {
						go func() { _ = s.runSourceRefresh(ctx, src.ID, job) }()
					}
				}
				continue
			}
			ticker = s.clock.NewTicker(delay)
			ticks = ticker.C()
		}
		select {
		case <-ctx.Done():
		case <-changed:
		case <-ticks:
		}
		if ticker != nil {
			ticker.Stop()
		}
	}
}

func (s *Scheduler) sourceSchedule(ctx context.Context, started time.Time, fallback time.Duration) ([]store.Source, time.Duration, error) {
	// Keep completion from retiring a job between the store read and active-job check.
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	srcs, err := s.sourceStore.ListSources(ctx)
	if err != nil {
		return nil, 0, err
	}
	delay := (store.Source{}).EffectiveRefreshInterval(fallback)
	now := s.clock.Now()
	var due []store.Source
	for id, until := range s.sourceRetryAfter {
		if !until.After(now) {
			delete(s.sourceRetryAfter, id)
		}
	}
	for _, src := range srcs {
		if !src.Enabled || src.Type == "manual" {
			continue
		}
		if s.sourceJobs[src.ID] != nil {
			continue
		}
		next := nextSourceRefresh(src, started, fallback)
		if retry := s.sourceRetryAfter[src.ID]; retry.After(next) {
			next = retry
		}
		remaining := next.Sub(now)
		if remaining <= 0 {
			due = append(due, src)
		} else if remaining < delay {
			delay = remaining
		}
	}
	return due, delay, nil
}

func nextSourceRefresh(src store.Source, started time.Time, fallback time.Duration) time.Time {
	last := src.LastRefresh
	if last.Before(started) {
		last = started
	}
	if last.IsZero() {
		return time.Time{}
	}
	return last.Add(src.EffectiveRefreshInterval(fallback))
}

// NextSourceRefresh reports the deadline used by the running scheduler.
func (s *Scheduler) NextSourceRefresh(src store.Source) time.Time {
	s.mu.Lock()
	cfg, started := s.cfg, s.startedAt
	s.mu.Unlock()
	if cfg.DisableFetch || !src.Enabled || src.Type == "manual" {
		return time.Time{}
	}
	next := nextSourceRefresh(src, started, cfg.FetchInterval)
	s.sourceMu.Lock()
	retry := s.sourceRetryAfter[src.ID]
	s.sourceMu.Unlock()
	if retry.After(next) {
		return retry
	}
	return next
}

func (s *Scheduler) beginSourceRefresh(ctx context.Context, id string) (*sourceRefreshJob, bool, error) {
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return nil, false, context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if job := s.sourceJobs[id]; job != nil {
		return job, false, nil
	}
	job := &sourceRefreshJob{id: newJobID(), done: make(chan struct{})}
	s.sourceJobs[id] = job
	s.jobWg.Add(1)
	return job, true, nil
}

func (s *Scheduler) finishSourceRefresh(id string, job *sourceRefreshJob, err error) {
	defer s.jobWg.Done()
	s.sourceMu.Lock()
	job.err = err
	delete(s.sourceJobs, id)
	if err != nil {
		s.sourceRetryAfter[id] = s.clock.Now().Add(time.Second)
	} else {
		delete(s.sourceRetryAfter, id)
	}
	close(job.done)
	s.sourceMu.Unlock()
	s.NotifySourcesChanged()
}

var ErrSourceDisabled = errors.New("source is disabled; enable it before refreshing")
