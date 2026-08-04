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
	"github.com/proxypool/proxypool/internal/eventbus"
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
	JobID  string
	Type   string // "check.progress" | "check.done" | "fetch.done" | "fetch.error"
	Done   int
	Total  int
	Alive  int
	Err    string
	Source string // source name for fetch events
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

	// Optional v2 dependencies. When nil the scheduler skips the corresponding
	// side effects (event publishing, source-state persistence), keeping it
	// backward compatible with the original tests.
	bus        *eventbus.Bus
	sourceStore SourceStore
	sourceMgr   SourceManager
	metrics     SchedulerMetrics
}

// SourceStore is the subset of the store the scheduler uses to persist source
// runtime state (lastRefresh/nodeCount/quality/lastError). It is the same as
// store.Store but aliased to keep the scheduler's surface minimal.
type SourceStore interface {
	SaveSource(ctx context.Context, s store.Source) error
	GetSource(ctx context.Context, id string) (store.Source, error)
	ListSources(ctx context.Context) ([]store.Source, error)
}

// SourceManager fetches a single source by id. When set, the scheduler can run
// per-source refresh jobs (RefreshSource / RefreshAll).
type SourceManager interface {
	FetchSource(ctx context.Context, id string) ([]model.RawProxy, error)
}

// SchedulerMetrics is the subset of the metrics package the scheduler drives
// (derive statuses + feed counters). Optional.
type SchedulerMetrics interface {
	RecordSuccess(nodeID string)
	RecordFailure(nodeID string) int64
	ResetFailStreak(nodeID string)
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

// WithEventBus injects an eventbus so the scheduler publishes fetch/check/log
// events for the WS layer.
func WithEventBus(b *eventbus.Bus) Option { return func(s *Scheduler) { s.bus = b } }

// WithSourceStore injects a source CRUD store for runtime-state persistence.
func WithSourceStore(ss SourceStore) Option { return func(s *Scheduler) { s.sourceStore = ss } }

// WithSourceManager injects a per-source fetch manager enabling RefreshSource.
func WithSourceManager(m SourceManager) Option { return func(s *Scheduler) { s.sourceMgr = m } }

// WithMetrics injects a metrics recorder for status derivation.
func WithMetrics(m SchedulerMetrics) Option { return func(s *Scheduler) { s.metrics = m } }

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
		Transport: rp.Transport,
		Alive:     false,
		Enabled:   true, // newly fetched nodes are enabled; operator can disable later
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

// publish fans an event out to every subscriber without blocking. It also
// forwards to the eventbus when configured so the WS layer (which subscribes
// to the bus) receives the same progress events.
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
	if s.bus != nil {
		// Translate the scheduler-internal Event into an eventbus.Event.
		et := eventbus.EventType(ev.Type)
		switch ev.Type {
		case "check.progress":
			s.bus.Publish(eventbus.CheckProgress(ev.Done, ev.Total, ev.Alive, ev.Total-ev.Alive, ev.JobID))
		case "check.done":
			s.bus.Publish(eventbus.CheckDone(ev.Done, ev.Total, ev.Alive, ev.Total-ev.Alive, ev.JobID, 0))
		case "fetch.done":
			s.bus.Publish(eventbus.FetchDone(ev.Source, ev.Total, ev.JobID, ev.Err))
		case "fetch.error":
			et = eventbus.EventLog
			s.bus.Publish(eventbus.LogEvent("error", "fetch: "+ev.Err))
		default:
			s.bus.Publish(eventbus.Event{Type: et, JobID: ev.JobID, Err: ev.Err, Total: ev.Total, Done: ev.Done})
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
		src := rp.Source
		ps = append(ps, s.rawToProxy(rp, src))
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
	now := s.clock.Now()
	for i := range checked {
		p := &checked[i]
		// Derive the contract status from the check result. Blacklisted /
		// disabled nodes keep their explicit status; others move to healthy /
		// unavailable. Pending nodes with no prior check stay pending only when
		// the checker did not actually probe them.
		p.Status = deriveStatus(*p)
		p.LastCheck = now
		if p.Alive {
			alive++
			p.LastSuccessAt = now
			p.SuccessCount++
			// Preserve LatestError set by the checker on an "alive" node
			// (e.g. unsupported-transport note for vmess grpc/h2).
			if s.metrics != nil {
				s.metrics.ResetFailStreak(p.ID)
				s.metrics.RecordSuccess(p.ID)
			}
		} else {
			p.LastFailureAt = now
			p.FailureCount++
			if s.metrics != nil {
				s.metrics.RecordFailure(p.ID)
			}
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

// deriveStatus returns the lifecycle status for a freshly-checked node,
// preserving explicit blacklist/disable markers.
func deriveStatus(p model.Proxy) model.NodeStatus {
	switch p.Status {
	case model.StatusBlacklisted, model.StatusDisabled:
		return p.Status
	}
	if !p.Alive {
		return model.StatusUnavailable
	}
	return model.StatusHealthy
}

// IsRunning reports whether a check run is currently in flight.
func (s *Scheduler) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeJob != ""
}

// RefreshSource runs a single source's fetcher by id, bulk-saves the parsed
// nodes, and updates the source's runtime state (lastRefresh / nodeCount /
// lastError / quality). Returns the job id and an error. When no source
// manager is configured it returns an error.
func (s *Scheduler) RefreshSource(ctx context.Context, id string) (string, error) {
	if s.sourceMgr == nil {
		return "", errors.New("no source manager")
	}
	jobID := newJobID()
	var src store.Source
	if s.sourceStore != nil {
		got, err := s.sourceStore.GetSource(ctx, id)
		if err != nil {
			return jobID, err
		}
		src = got
	}
	raws, err := s.sourceMgr.FetchSource(ctx, id)
	now := s.clock.Now()
	if s.sourceStore != nil {
		src.ID = id
		src.LastRefresh = now
		src.NextRefresh = now.Add(refreshInterval(src.RefreshInterval))
		if err != nil {
			src.LastError = err.Error()
			src.Quality = "poor"
		} else {
			src.LastError = ""
			src.NodeCount = len(raws)
			src.Quality = qualityFor(len(raws))
		}
		_ = s.sourceStore.SaveSource(ctx, src)
	}
	if err != nil {
		s.publish(Event{JobID: jobID, Type: "fetch.error", Err: err.Error(), Source: src.Name})
		return jobID, err
	}
	ps := make([]model.Proxy, 0, len(raws))
	for _, rp := range raws {
		ps = append(ps, s.rawToProxy(rp, src.Name))
	}
	if len(ps) > 0 {
		if err := s.store.BulkSave(ctx, ps); err != nil {
			s.publish(Event{JobID: jobID, Type: "fetch.error", Err: err.Error(), Source: src.Name})
			return jobID, err
		}
	}
	s.publish(Event{JobID: jobID, Type: "fetch.done", Total: len(ps), Source: src.Name})
	return jobID, nil
}

// RefreshAll refreshes every source in the source store, returning a single
// job id that aggregates the run.
func (s *Scheduler) RefreshAll(ctx context.Context) (string, error) {
	if s.sourceStore == nil {
		return "", errors.New("no source store")
	}
	jobID := newJobID()
	srcs, err := s.sourceStore.ListSources(ctx)
	if err != nil {
		return jobID, err
	}
	for _, src := range srcs {
		if !src.Enabled {
			continue
		}
		_, _ = s.RefreshSource(ctx, src.ID)
	}
	return jobID, nil
}

// refreshInterval parses a "6h"-style duration; defaults to 6h.
func refreshInterval(s string) time.Duration {
	if s == "" {
		return 6 * time.Hour
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 6 * time.Hour
	}
	return d
}

// qualityFor maps a node count to a coarse quality label.
func qualityFor(n int) string {
	switch {
	case n >= 100:
		return "excellent"
	case n >= 30:
		return "good"
	case n >= 5:
		return "fair"
	default:
		return "poor"
	}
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
