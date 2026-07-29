// Package scheduler runs the periodic fetch and check loops that keep the
// proxy pool fresh. It is fully injectable: the store, fetcher (source manager),
// and checker are interfaces so tests can drive it deterministically with a
// fake clock and stub dependencies.
//
// The scheduler emits progress events on a channel that the WebSocket layer
// subscribes to. Manual triggers (TriggerCheck / TriggerFetch) are idempotent:
// a concurrent TriggerCheck while a run is active returns the in-flight job id
// instead of starting a second run.
package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/proxypool/proxypool/internal/checker"
	"github.com/proxypool/proxypool/internal/model"
	"github.com/proxypool/proxypool/internal/store"
)

// Clock abstracts time so tests can advance it deterministically.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
	NewTicker(d time.Duration) Ticker
}

// Ticker is the interface satisfied by time.Ticker.
type Ticker interface {
	C() <-chan time.Time
	Stop()
}

// realClock uses the standard library.
type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
func (realClock) NewTicker(d time.Duration) Ticker       { return &realTicker{T: time.NewTicker(d)} }

type realTicker struct{ T *time.Ticker }

func (t *realTicker) C() <-chan time.Time { return t.T.C }
func (t *realTicker) Stop()               { t.T.Stop() }

// Fetcher is the subset of the source manager the scheduler needs.
type Fetcher interface {
	// FetchAll runs every enabled source and returns the aggregate raw proxies.
	FetchAll(ctx context.Context) ([]model.RawProxy, error)
}

// Checker is the subset of the checker the scheduler needs.
type Checker interface {
	Check(ctx context.Context, ps []model.Proxy) []model.Proxy
}

// Store is the subset of the store the scheduler needs. It is exactly
// store.Store, aliased here so the scheduler's API reads cleanly and stays
// decoupled from store's concrete types in its exported surface.
type Store = store.Store

// allFilter returns the zero store.Filter that matches every proxy.
func allFilter() store.Filter { return store.Filter{} }

// Event is a progress / lifecycle message published by the scheduler.
type Event struct {
	JobID string
	Type  string // "check.progress" | "check.done" | "fetch.done" | "fetch.error"
	Done  int
	Total int
	Alive int
	Err   string
}

// Config holds the loop intervals.
type Config struct {
	FetchInterval time.Duration
	CheckInterval time.Duration
}

// Scheduler orchestrates the fetch + check loops and publishes progress.
type Scheduler struct {
	fetcher Fetcher
	checker Checker
	store   Store
	cfg     Config
	clock   Clock

	mu        sync.Mutex
	activeJob string // job id of an in-flight check, "" when idle
	stopped   bool

	subs   map[chan Event]struct{}
	subsMu sync.RWMutex

	// rawToProxy converts a RawProxy to an unchecked model.Proxy with a stable
	// ID and source attribution. Defaults to DefaultRawToProxy.
	rawToProxy func(rp model.RawProxy, source string) model.Proxy

	// afterHooks lets tests observe loop firings without parsing events.
	afterCheck func(jobID string, alive int)
}

// Option configures a Scheduler.
type Option func(*Scheduler)

// WithClock injects a clock (for tests).
func WithClock(c Clock) Option { return func(s *Scheduler) { s.clock = c } }

// WithRawToProxy overrides the RawProxy -> Proxy converter.
func WithRawToProxy(f func(rp model.RawProxy, source string) model.Proxy) Option {
	return func(s *Scheduler) { s.rawToProxy = f }
}

// WithAfterCheck registers a callback invoked after each check run completes.
func WithAfterCheck(f func(jobID string, alive int)) Option {
	return func(s *Scheduler) { s.afterCheck = f }
}

// New builds a scheduler.
func New(fetcher Fetcher, chk Checker, store Store, cfg Config, opts ...Option) *Scheduler {
	s := &Scheduler{
		fetcher:    fetcher,
		checker:    chk,
		store:      store,
		cfg:        cfg,
		clock:      realClock{},
		subs:       make(map[chan Event]struct{}),
		rawToProxy: DefaultRawToProxy,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// DefaultRawToProxy converts a RawProxy to an unchecked Proxy: alive=false, no
// country/latency, with a stable ID and the source name recorded.
func DefaultRawToProxy(rp model.RawProxy, source string) model.Proxy {
	now := time.Now()
	return model.Proxy{
		ID:        model.ProxyID(rp.Host, rp.Port, rp.Scheme),
		Host:      rp.Host,
		Port:      rp.Port,
		Scheme:    rp.Scheme,
		Username:  rp.Username,
		Password:  rp.Password,
		Source:    source,
		Raw:       rp.Raw,
		Alive:     false,
		CreatedAt: now,
	}
}

// Subscribe returns a channel that receives Event messages. The caller must
// call Unsubscribe to release it. The channel is buffered so a slow consumer
// does not block the scheduler.
func (s *Scheduler) Subscribe() chan Event {
	ch := make(chan Event, 16)
	s.subsMu.Lock()
	s.subs[ch] = struct{}{}
	s.subsMu.Unlock()
	return ch
}

// Unsubscribe removes and drains a subscription channel.
func (s *Scheduler) Unsubscribe(ch chan Event) {
	s.subsMu.Lock()
	delete(s.subs, ch)
	s.subsMu.Unlock()
	close(ch)
}

// publish fans an event out to every subscriber without blocking.
func (s *Scheduler) publish(ev Event) {
	s.subsMu.RLock()
	defer s.subsMu.RUnlock()
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
			// Drop on full; progress events are best-effort.
		}
	}
}

// Start launches the fetch and check loops until ctx is cancelled. It blocks
// until both loops have exited.
func (s *Scheduler) Start(ctx context.Context) error {
	fetchTick := s.clock.NewTicker(s.cfg.FetchInterval)
	defer fetchTick.Stop()
	checkTick := s.clock.NewTicker(s.cfg.CheckInterval)
	defer checkTick.Stop()

	// Kick once immediately so a fresh install isn't idle until the first tick.
	go func() { _ = s.runFetch(ctx) }()
	go func() { _ = s.runCheck(ctx) }()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s.fetchLoop(ctx, fetchTick) }()
	go func() { defer wg.Done(); s.checkLoop(ctx, checkTick) }()
	wg.Wait()
	return ctx.Err()
}

// fetchLoop fires a fetch on every tick until ctx is cancelled.
func (s *Scheduler) fetchLoop(ctx context.Context, tk Ticker) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C():
			_ = s.runFetch(ctx)
		}
	}
}

// checkLoop fires a check on every tick until ctx is cancelled.
func (s *Scheduler) checkLoop(ctx context.Context, tk Ticker) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C():
			_ = s.runCheck(ctx)
		}
	}
}

// TriggerFetch runs a fetch immediately. It is safe to call concurrently.
func (s *Scheduler) TriggerFetch(ctx context.Context) error {
	return s.runFetch(ctx)
}

// runFetch invokes the fetcher and bulk-saves the raw proxies as unchecked.
func (s *Scheduler) runFetch(ctx context.Context) error {
	if s.fetcher == nil {
		return errors.New("no fetcher")
	}
	raws, err := s.fetcher.FetchAll(ctx)
	if err != nil {
		s.publish(Event{Type: "fetch.error", Err: err.Error()})
		return err
	}
	ps := make([]model.Proxy, 0, len(raws))
	for _, rp := range raws {
		ps = append(ps, s.rawToProxy(rp, ""))
	}
	if len(ps) > 0 {
		if err := s.store.BulkSave(ctx, ps); err != nil {
			s.publish(Event{Type: "fetch.error", Err: err.Error()})
			return err
		}
	}
	s.publish(Event{Type: "fetch.done", Total: len(ps)})
	return nil
}

// TriggerCheck starts a check run. If a run is already active it returns the
// in-flight job id and ErrAlreadyRunning. The returned job id uniquely labels
// the run for progress events.
func (s *Scheduler) TriggerCheck(ctx context.Context) (string, error) {
	jobID := newJobID()
	s.mu.Lock()
	if s.activeJob != "" {
		id := s.activeJob
		s.mu.Unlock()
		return id, ErrAlreadyRunning
	}
	s.activeJob = jobID
	s.mu.Unlock()

	// Run synchronously so callers (and tests) observe completion. Progress is
	// published as the run proceeds.
	go s.runCheckWithJob(ctx, jobID)
	return jobID, nil
}

// ErrAlreadyRunning is returned by TriggerCheck when a run is in flight.
var ErrAlreadyRunning = errors.New("check already running")

// runCheck is the tick-driven entry point; it generates its own job id.
func (s *Scheduler) runCheck(ctx context.Context) error {
	jobID := newJobID()
	s.mu.Lock()
	if s.activeJob != "" {
		s.mu.Unlock()
		return ErrAlreadyRunning
	}
	s.activeJob = jobID
	s.mu.Unlock()
	return s.runCheckWithJob(ctx, jobID)
}

// runCheckWithJob lists all proxies, runs the checker, persists results, and
// publishes progress + done events.
func (s *Scheduler) runCheckWithJob(ctx context.Context, jobID string) error {
	defer func() {
		s.mu.Lock()
		if s.activeJob == jobID {
			s.activeJob = ""
		}
		s.mu.Unlock()
	}()

	ps, err := s.store.List(ctx, allFilter())
	if err != nil {
		s.publish(Event{JobID: jobID, Type: "check.done", Err: err.Error()})
		return err
	}
	total := len(ps)
	s.publish(Event{JobID: jobID, Type: "check.progress", Total: total, Done: 0, Alive: 0})

	checked := s.checker.Check(ctx, ps)
	alive := 0
	for _, p := range checked {
		if p.Alive {
			alive++
		}
	}
	if err := s.store.BulkSave(ctx, checked); err != nil {
		s.publish(Event{JobID: jobID, Type: "check.done", Err: err.Error()})
		return err
	}
	s.publish(Event{JobID: jobID, Type: "check.progress", Total: total, Done: total, Alive: alive})
	s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Alive: alive})
	if s.afterCheck != nil {
		s.afterCheck(jobID, alive)
	}
	return nil
}

// IsRunning reports whether a check run is currently in flight.
func (s *Scheduler) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeJob != ""
}

// newJobID returns a short random hex id.
func newJobID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// compile-time interface checks.
var (
	_ Checker = (*checker.Checker)(nil)
)
