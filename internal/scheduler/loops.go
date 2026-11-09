package scheduler

import (
	"context"
	"time"
)

func (s *Scheduler) intervalLoop(ctx context.Context, kind intervalKind, run func()) {
	var ticker Ticker
	var ticks <-chan time.Time
	current := time.Duration(-1)
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()
	for {
		cfg, changed := s.configSnapshot()
		interval := cfg.CheckInterval
		switch kind {
		case intervalFetch:
			interval = cfg.FetchInterval
			if cfg.DisableFetch {
				interval = 0
			}
		case intervalReaper:
			interval = cfg.ReaperInterval
		}
		if interval != current {
			if ticker != nil {
				ticker.Stop()
			}
			ticker, ticks = nil, nil
			if interval > 0 {
				ticker = s.clock.NewTicker(interval)
				ticks = ticker.C()
			}
			current = interval
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticks:
			run()
		}
	}
}
