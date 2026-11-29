// Package scheduler runs the periodic fetch and check loops that keep the
// proxy pool fresh. It is fully injectable: the store, fetcher (source manager),
// and checker are interfaces so tests can drive it deterministically with a
// fake clock and stub dependencies.
//
// The scheduler emits progress/lifecycle events on a channel that the WebSocket
// layer subscribes to: check.progress / check.done during a check run, and
// fetch.start / fetch.done / fetch.error during a fetch or per-source refresh.
// runRefreshAll publishes an aggregate fetch.start (with the enabled source
// count) plus a per-source fetch.start for each card, then a final aggregate
// fetch.done.
//
// RefreshOnStartup controls the boot kick (Start): when true (the production
// default) Start runs an immediate fetch THEN a check — sequenced, not
// concurrently — so the check probes the freshly-fetched nodes rather than
// stale persisted state. Manual triggers (TriggerCheck / TriggerFetch /
// RefreshSource / RefreshAll) are idempotent: a concurrent TriggerCheck while
// a run is active returns the in-flight job id instead of starting a second
// run. Manual triggers run under the scheduler's long-lived root context, not
// the per-HTTP-request context, so probes outlive the originating handler.
package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/nodelock"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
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

// progressChecker is an optional checker that streams incremental results so
// the scheduler can persist healthy nodes and publish progress *during* a long
// run instead of only at the very end. checker.Checker implements it.
type progressChecker interface {
	CheckWithProgress(ctx context.Context, ps []model.Proxy, progress checker.Progress, batchSize ...int) []model.Proxy
}

// Store is the subset of the store the scheduler needs. It is exactly
// store.Store, aliased here so the scheduler's API reads cleanly and stays
// decoupled from store's concrete types in its exported surface.
type Store = store.Store

// allFilter returns the zero store.Filter that matches every proxy.
func allFilter() store.Filter { return store.Filter{} }

// Event is a progress / lifecycle message published by the scheduler.
type Event struct {
	JobID    string
	Type     string // "check.progress" | "check.done" | "fetch.start" | "fetch.done" | "fetch.error"
	Done     int
	Total    int
	Alive    int
	Skipped  int
	Err      string
	Source   string // source name for fetch events
	SourceID string
}

// Config holds the loop intervals.
type Config struct {
	Cleanup         config.CleanupConfig
	ProbeParameters probe.Parameters
	FetchInterval   time.Duration
	CheckInterval   time.Duration
	// RefreshOnStartup controls the startup kick: when true (the default the API
	// layer applies) Start() runs an immediate fetch+check on boot so a freshly
	// restarted instance re-acquires its proxy set and re-probes liveness instead
	// of serving stale persisted state until the first tick. When false the loops
	// only fire on their intervals (useful for tests).
	RefreshOnStartup bool

	// NodeTTL is the absolute lifetime stamped onto freshly-fetched nodes as
	// ExpiresAt = now + NodeTTL. A zero value disables expiry entirely — nodes
	// never expire and reaperLoop does nothing — matching the historical
	// "stale pruning is a separate concern" behavior. Manually-added nodes
	// (Source == "manual") are never given an ExpiresAt, so they survive the
	// reaper even when NodeTTL is set.
	NodeTTL time.Duration

	// ReaperInterval is how often reaperLoop wakes to call store.DeleteStale
	// and drop nodes whose ExpiresAt is in the past. A zero value disables the
	// reaper loop (no periodic sweep), even when NodeTTL is set — useful for
	// tests. The API layer seeds a 1h default.
	ReaperInterval time.Duration

	// DisableFetch pauses scheduled fetching; startup and manual refresh stay independent.
	DisableFetch bool
}

// Scheduler orchestrates the fetch + check loops and publishes progress.
type Scheduler struct {
	fetcher Fetcher
	checker Checker
	store   Store
	cfg     Config
	clock   Clock

	// mu guards s.cfg (hot-reload via UpdateConfig) and the activeJob
	// bookkeeping. It is a plain Mutex (not RWMutex): every access is either a
	// brief read (fetchInterval/checkInterval/reaperInterval on a loop tick, the
	// NodeTTL snapshot at the top of saveFetched) or a brief write
	// (UpdateConfig, TriggerCheck/runCheck activeJob). None of these are held
	// across a blocking operation, so a writer is never starved by a reader.
	mu               sync.Mutex
	activeJob        string // job id of an in-flight check, "" when idle
	activeCheckIDs   []string
	lastCheck        CheckStatus
	stopping         bool
	startedAt        time.Time
	configChanged    chan struct{}
	sourceMu         sync.Mutex
	sourceJobs       map[string]*sourceRefreshJob
	sourceSlots      chan struct{}
	sourceRetryAfter map[string]time.Time

	// nodeWriteGuard serializes every node read-modify-write in this process:
	// saveFetched and persistCheckedBatch here, and persistProbe in
	// internal/api. RefreshAll refreshes sources concurrently, and each calls
	// saveFetched with only its own source's nodes, so without a lock two
	// concurrent refreshes for the same host:port under different schemes both
	// read the store before either writes — neither sees the other's fresh node
	// and both persist, leaving a cross-protocol duplicate that never converges.
	// It also closes the cross-package clobber: an api probe's Get→merge→Save and
	// a check writeback's Get→merge→BulkSave must not interleave, or the later
	// write reverts the other's Raw/Transport/Name/credentials to its pre-read
	// snapshot. main constructs ONE nodelock.Guard and injects it here
	// (WithNodeWriteGuard) and into the api server, so all three paths share it;
	// when unwired, New allocates a private guard so an isolated scheduler still
	// serializes its own paths.
	nodeWriteGuard *nodelock.Guard

	// progress of the in-flight check job; read by check-active. Guarded by
	// progMu. Reset at the start of each run.
	progMu        sync.Mutex
	progDone      int
	progTotal     int
	progAlive     int
	progSkipped   int
	progUnhealthy int

	subs   map[chan Event]struct{}
	subsMu sync.RWMutex

	cleanupStatus CleanupStatus
	activeLookup  func(string) int
	// rootCtx is the long-lived background context manual triggers
	// (TriggerCheck / RefreshSource / RefreshAll) run under. It must NOT be the
	// per-request context the API passes in, because that is cancelled the moment
	// the HTTP handler returns — which would abort every in-flight probe mid-run
	// and mark every node dead. It is set in Start, or lazily to
	// context.Background() on first trigger when Start was never called (tests).
	rootCtx   context.Context
	rootCtxMu sync.Mutex

	// Includes owned source jobs, even when a caller waits synchronously.
	jobWg sync.WaitGroup

	// rawToProxy converts a RawProxy to an unchecked model.Proxy with a stable
	// ID and source attribution. Defaults to DefaultRawToProxy.
	rawToProxy func(rp model.RawProxy, source string) model.Proxy

	// afterHooks lets tests observe loop firings without parsing events.
	afterCheck func(jobID string, alive int)

	// Optional v2 dependencies. When nil the scheduler skips the corresponding
	// side effects (event publishing, source-state persistence), keeping it
	// backward compatible with the original tests.
	bus         *eventbus.Bus
	sourceStore SourceStore
	sourceMgr   SourceManager
	metrics     SchedulerMetrics

	// logger is the leveled runtime logger for fetch/check/reaper errors and
	// lifecycle notices. A nil logger is safe (logx drops everything) so tests
	// and callers that opt out of logging can pass nil via WithLogger(nil).
	logger *logx.Logger

	// leaseLookup returns the active sticky-lease count for an egress IP. When
	// non-nil, reaperLoop walks the store via List and skips evicting expired
	// non-manual nodes whose egress IP still serves one or more active sticky
	// leases, instead of store.DeleteStale's blunt expiry sweep. When nil
	// (sticky disabled, or unwired), reaperLoop delegates to store.DeleteStale
	// unchanged — zero regression. Duck-typed so the scheduler does not import
	// internal/sticky. A node whose EgressIP was never captured ("") reports a
	// lease count of 0 and is reaped normally; only actively-pinned nodes are
	// retained.
	leaseLookup func(egressIP string) int64
}

// SourceStore is the subset of the store the scheduler uses to persist source
// runtime state (lastRefresh/nodeCount/quality/lastError). It is the same as
// store.Store but aliased to keep the scheduler's surface minimal.
type SourceStore interface {
	SaveSource(ctx context.Context, s store.Source) error
	UpdateSource(ctx context.Context, id string, update func(*store.Source) error) error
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

// promSchedulerMetrics is the optional interface the scheduler uses to record
// check/fetch durations for the Prometheus /metrics endpoint. The concrete
// *metrics.Metrics satisfies it; the stub used in tests does not.
type promSchedulerMetrics interface {
	RecordCheckResult(duration time.Duration, alive, total int)
	RecordFetchResult(source string, duration time.Duration, err error)
}

// Option configures a Scheduler.
type Option func(*Scheduler)

// WithClock injects a clock (for tests).
func WithClock(c Clock) Option { return func(s *Scheduler) { s.clock = c } }

// WithEventBus injects an eventbus so the scheduler publishes fetch/check/log
// events for the WS layer.
func WithEventBus(b *eventbus.Bus) Option { return func(s *Scheduler) { s.bus = b } }

// WithSourceStore injects a source CRUD store for runtime-state persistence.
func WithSourceStore(ss SourceStore) Option { return func(s *Scheduler) { s.sourceStore = ss } }

// WithSourceManager injects a per-source fetch manager enabling RefreshSource.
func WithSourceManager(m SourceManager) Option { return func(s *Scheduler) { s.sourceMgr = m } }

// WithMetrics injects a metrics recorder for status derivation.
func WithMetrics(m SchedulerMetrics) Option { return func(s *Scheduler) { s.metrics = m } }

// WithLogger injects a leveled runtime logger. A nil logger disables logging
// (logx is nil-safe) — useful for tests that do not want scheduler diagnostics
// polluting their output.
func WithLogger(l *logx.Logger) Option { return func(s *Scheduler) { s.logger = l } }

// WithLeaseLookup injects the sticky-lease active-count reader used by
// reaperLoop to retain expired nodes that still serve live sticky leases. Pass
// nil (or omit the option) to keep the original store.DeleteStale sweep — this
// is the default when sticky is disabled or unwired, so unwired callers see no
// behavior change. The function is duck-typed as a plain func(string) int64 so
// the scheduler does not import internal/sticky; entry wires it to the sticky
// lease table's per-IP load counter.
func WithLeaseLookup(fn func(egressIP string) int64) Option {
	return func(s *Scheduler) { s.leaseLookup = fn }
}

// WithNodeWriteGuard injects the process-wide node read-modify-write guard that
// makes this scheduler's saveFetched/persistCheckedBatch mutually exclusive with
// each other AND with internal/api's persistProbe. main constructs one
// nodelock.Guard and passes the same instance to both, closing the
// cross-package clobber where an api probe write landing inside a check
// writeback's Get→BulkSave window was reverted. A nil guard is ignored (the
// private default allocated by New stays in place), so unwired callers and
// tests are unaffected.
func WithNodeWriteGuard(g *nodelock.Guard) Option {
	return func(s *Scheduler) {
		if g != nil {
			s.nodeWriteGuard = g
		}
	}
}

// New builds a scheduler.
func New(fetcher Fetcher, chk Checker, store Store, cfg Config, opts ...Option) *Scheduler {
	s := &Scheduler{
		fetcher:          fetcher,
		checker:          chk,
		store:            store,
		cfg:              cfg,
		clock:            realClock{},
		subs:             make(map[chan Event]struct{}),
		rawToProxy:       DefaultRawToProxy,
		nodeWriteGuard:   nodelock.New(),
		configChanged:    make(chan struct{}),
		sourceJobs:       make(map[string]*sourceRefreshJob),
		sourceSlots:      make(chan struct{}, 6),
		sourceRetryAfter: make(map[string]time.Time),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// UpdateConfig wakes the running loops so shorter intervals apply immediately.
func (s *Scheduler) UpdateConfig(cfg Config) {
	s.mu.Lock()
	s.cfg = cfg
	close(s.configChanged)
	s.configChanged = make(chan struct{})
	s.mu.Unlock()
}

// NotifySourcesChanged re-evaluates source deadlines after a CRUD operation.
func (s *Scheduler) NotifySourcesChanged() {
	s.mu.Lock()
	close(s.configChanged)
	s.configChanged = make(chan struct{})
	s.mu.Unlock()
}

func (s *Scheduler) configSnapshot() (Config, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg, s.configChanged
}

func (s *Scheduler) startBackgroundJob() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return false
	}
	s.jobWg.Add(1)
	return true
}

// currentInterval returns one of the loop intervals (fetch/check/reaper) under
// s.mu. Centralizing the lock keeps the per-tick "did the interval change?"
// reads in the loops uniform and trivially correct under concurrent
// UpdateConfig calls.
func (s *Scheduler) currentInterval(kind intervalKind) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case intervalFetch:
		return s.cfg.FetchInterval
	case intervalCheck:
		return s.cfg.CheckInterval
	case intervalReaper:
		return s.cfg.ReaperInterval
	default:
		return 0
	}
}

// snapshotNodeTTL returns a copy of the current NodeTTL under s.mu so saveFetched
// reads a stable value for the whole RMW instead of re-reading s.cfg (which
// UpdateConfig could swap mid-save, stamping half the batch with the old TTL
// and half with the new). The value is read once at the top of saveFetched.
func (s *Scheduler) snapshotNodeTTL() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.NodeTTL
}

// intervalKind labels the three loop intervals for currentInterval.
type intervalKind uint8

const (
	intervalFetch intervalKind = iota
	intervalCheck
	intervalReaper
)

// DefaultRawToProxy converts a RawProxy to an unchecked Proxy: alive=false, no
// country/latency, with a stable ID and the source name recorded.
func DefaultRawToProxy(rp model.RawProxy, source string) model.Proxy {
	now := time.Now()
	p := model.Proxy{
		Relays:    rp.Relays,
		Host:      rp.Host,
		Port:      rp.Port,
		Scheme:    rp.Scheme,
		Username:  rp.Username,
		Password:  rp.Password,
		Source:    source,
		SourceID:  rp.SourceID,
		Raw:       rp.Raw,
		Transport: rp.Transport,
		Alive:     false,
		Enabled:   true, // newly fetched nodes are enabled; operator can disable later
		CreatedAt: now,
	}
	// The storage key and the dedup key must cover the same config-semantic
	// fields: ConfigHashOf (dedup) already distinguishes credentials/transport
	// while ProxyID(host,port,scheme) did not, so two same-host/different-password
	// nodes survived dedup but then collided on the primary key. ProxyIdentity
	// closes that gap and, for credential-less nodes, reproduces the legacy
	// ProxyID so existing records are matched in place.
	p.ConfigHash = model.ConfigHashOf(p)
	p.ID = model.ProxyIdentity(p)
	p.RecordDiscovery(p.SourceID, p.Source, now)
	return p
}

// dedupByHostPort keeps protocol and credential variants as distinct connection configs.
func dedupByHostPort(fresh []model.Proxy) []model.Proxy { return model.Deduplicate(fresh) }

func (s *Scheduler) saveFetched(ctx context.Context, fresh []model.Proxy) error {
	return s.saveFetchedMeasured(ctx, fresh, nil)
}

func (s *Scheduler) saveFetchedMeasured(ctx context.Context, fresh []model.Proxy, stats *store.SourceYield) error {
	if stats != nil {
		stats.Skipped = len(fresh)
	}
	if len(fresh) == 0 {
		return nil
	}
	ttl := s.snapshotNodeTTL()
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	sources := make(map[string]store.Source)
	if s.sourceStore != nil {
		out := fresh[:0]
		for _, p := range fresh {
			if p.SourceID != "" {
				src, ok := sources[p.SourceID]
				if !ok {
					var err error
					src, err = s.sourceStore.GetSource(ctx, p.SourceID)
					if err != nil && !errors.Is(err, store.ErrSourceNotFound) {
						return err
					}
					if errors.Is(err, store.ErrSourceNotFound) {
						src = store.Source{}
					}
					sources[p.SourceID] = src
				}
				if !src.Enabled {
					continue
				}
				p.Source = src.Name
			}
			out = append(out, p)
		}
		fresh = out
	}
	if len(fresh) == 0 {
		return nil
	}
	retired, err := s.store.Retirements(ctx)
	if err != nil {
		return err
	}
	allowed := fresh[:0]
	for _, p := range fresh {
		if r, ok := retired[model.ConfigHashOf(p)]; ok && s.clock.Now().Before(r.Until) {
			continue
		}
		allowed = append(allowed, p)
	}
	fresh = allowed
	ids := make([]string, 0, 2*len(fresh))
	for i := range fresh {
		fresh[i].ConfigHash = model.ConfigHashOf(fresh[i])
		ids = append(ids, fresh[i].ID)
		if legacyID := model.LegacyProxyID(fresh[i]); legacyID != fresh[i].ID {
			ids = append(ids, legacyID)
		}
	}
	byID, err := store.GetMany(ctx, s.store, ids)
	if err != nil {
		return err
	}
	legacy := make(map[string]string)
	manualSources := map[string]bool{}
	for i := range fresh {
		f := &fresh[i]
		f.RecordDiscovery(f.SourceID, f.Source, s.clock.Now())
		old, ok := byID[f.ID]
		key := model.LegacyProxyID(*f)
		if previous, found := byID[key]; found && key != f.ID && model.ConfigHashOf(previous) == f.ConfigHash {
			legacy[f.ID] = key
			if !ok {
				old, ok = previous, true
			}
		}
		if stats != nil {
			if ok {
				stats.Existing++
			} else {
				stats.New++
			}
		}
		if ok {
			if old.SourceID != "" && !old.UserManaged {
				manual, seen := manualSources[old.SourceID]
				if !seen {
					src, found := sources[old.SourceID]
					var err error
					if !found {
						src, err = s.store.GetSource(ctx, old.SourceID)
					}
					if err != nil && !errors.Is(err, store.ErrSourceNotFound) {
						return err
					}
					manual = err == nil && src.Type == "manual"
					manualSources[old.SourceID] = manual
				}
				old.UserManaged = manual
			}
			preserveStoredState(f, old, ttl, s.clock.Now(), false)
		} else if ttl > 0 && f.Source != "manual" {
			f.ExpiresAt = s.clock.Now().Add(ttl)
		}
	}
	if err := s.store.BulkSave(ctx, fresh); err != nil {
		return err
	}
	if stats != nil {
		stats.Skipped -= len(fresh)
	}
	for _, key := range legacy {
		if err := s.store.Delete(ctx, key); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

func preserveStoredState(f *model.Proxy, old model.Proxy, nodeTTL time.Duration, now time.Time, noTTL bool) {
	f.MergeDiscoveries(old)
	f.UserManaged = old.UserManaged || old.Source == "manual"
	if f.UserManaged {
		f.Source, f.SourceID = old.Source, old.SourceID
	}
	f.Observation = old.Observation
	f.LatestError = old.LatestCheckError()
	f.Scenarios = old.Scenarios
	f.AnonymityValidUntil = old.AnonymityValidUntil
	f.Stability = old.Stability
	f.Alive = old.Alive
	f.HealthExpiresAt = old.HealthExpiresAt
	f.AutoBlacklisted = old.AutoBlacklisted
	f.QuarantinedUntil = old.QuarantinedUntil
	f.ProbeFailureStreak = old.ProbeFailureStreak
	f.ProbeFailureSince = old.ProbeFailureSince
	f.NextCheckAt = old.NextCheckAt
	f.Name = old.Name
	f.Pinned, f.Retained, f.Asset = old.Pinned, old.Retained, old.Asset
	f.AllowedClientIDs = append([]string(nil), old.AllowedClientIDs...)
	f.Tags = old.Tags
	f.IPQualityScore = old.IPQualityScore
	f.IPQualityType = old.IPQualityType
	f.IPQualityStatus = old.IPQualityStatus
	f.ASN = old.ASN
	f.ASOrg = old.ASOrg
	if old.LatencyMs > 0 {
		f.LatencyMs = old.LatencyMs
	}
	if old.SpeedKBps > 0 {
		f.SpeedKBps = old.SpeedKBps
	}
	if !old.LastCheck.IsZero() {
		f.LastCheck = old.LastCheck
	}
	if !old.LastSuccessAt.IsZero() {
		f.LastSuccessAt = old.LastSuccessAt
	}
	if !old.LastFailureAt.IsZero() {
		f.LastFailureAt = old.LastFailureAt
	}
	if old.SuccessCount > 0 {
		f.SuccessCount = old.SuccessCount
	}
	if old.FailureCount > 0 {
		f.FailureCount = old.FailureCount
	}
	if old.UploadTotal > 0 {
		f.UploadTotal = old.UploadTotal
	}
	if old.DownloadTotal > 0 {
		f.DownloadTotal = old.DownloadTotal
	}
	if old.Status != "" {
		f.Status = old.Status
	}
	f.Enabled = old.Enabled
	if old.Anonymity != "" {
		f.Anonymity = old.Anonymity
		f.AnonymityEvidence = old.AnonymityEvidence
	}
	if old.Country != "" {
		f.Country = old.Country
	}
	if old.CountryName != "" {
		f.CountryName = old.CountryName
	}
	if old.Region != "" {
		f.Region = old.Region
	}
	if !old.CreatedAt.IsZero() {
		f.CreatedAt = old.CreatedAt
	}
	if old.EgressIP != "" {
		f.EgressIP = old.EgressIP
	}
	if !noTTL && nodeTTL > 0 && !f.UserManaged && f.Source != "manual" {
		f.ExpiresAt = now.Add(nodeTTL)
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
	if ev.Type == "check.done" {
		s.mu.Lock()
		s.lastCheck = CheckStatus{JobID: ev.JobID, Done: ev.Done, Total: ev.Total, Healthy: ev.Alive, Unhealthy: max(0, ev.Done-ev.Alive-ev.Skipped), Skipped: ev.Skipped, Persisted: max(0, ev.Done-ev.Skipped), Err: ev.Err}
		s.mu.Unlock()
	}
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
			out := eventbus.CheckProgress(ev.Done, ev.Total, ev.Alive, max(0, ev.Done-ev.Alive-ev.Skipped), ev.JobID)
			out.Skipped = ev.Skipped
			out.Persisted = max(0, ev.Done-ev.Skipped)
			s.bus.Publish(out)
		case "check.done":
			out := eventbus.CheckDone(ev.Done, ev.Total, ev.Alive, max(0, ev.Done-ev.Alive-ev.Skipped), ev.JobID, 0)
			out.Skipped = ev.Skipped
			out.Persisted = max(0, ev.Done-ev.Skipped)
			out.Err = ev.Err
			s.bus.Publish(out)
		case "fetch.done":
			out := eventbus.FetchDone(ev.Source, ev.Total, ev.JobID, ev.Err)
			out.SourceID = ev.SourceID
			s.bus.Publish(out)
		case "fetch.start":
			out := eventbus.FetchStart(ev.Source, ev.JobID, ev.Total)
			out.SourceID = ev.SourceID
			s.bus.Publish(out)
		case "fetch.error":
			// Publish as a fetch.error event (not a log) so the frontend's
			// source-card onFetch handler can attribute the failure to the
			// source and show its error toast + stop the refresh animation.
			out := eventbus.FetchError(ev.Source, ev.JobID, ev.Err)
			out.SourceID = ev.SourceID
			s.bus.Publish(out)
		default:
			s.bus.Publish(eventbus.Event{Type: et, JobID: ev.JobID, Err: ev.Err, Total: ev.Total, Done: ev.Done, Source: ev.Source})
		}
	}
}

// publishLog publishes a log Event on the bus (if any). This is the single
// producer for /api/logs and the WS "log" channel: bridgeLogs (main.go)
// subscribes to the bus and pushes every EventLog into the logbuf ring, so a
// log only reaches /api/logs once the scheduler emits one here. The level is
// forwarded verbatim (e.g. "error"/"warn"/"info"); the bus sets the timestamp.
// A nil bus makes this a no-op so tests without an eventbus are unaffected.
func (s *Scheduler) publishLog(level, message string) {
	if s.bus == nil {
		return
	}
	s.bus.Publish(eventbus.LogEvent(level, message))
}

// publishNodeEvent publishes a node lifecycle Event (status flip or blacklist)
// on the bus so the WS "node.event" channel surfaces it. The message is the
// human-readable cause. A nil bus makes this a no-op.
func (s *Scheduler) publishNodeEvent(p *model.Proxy, status, message string) {
	if s.bus == nil {
		return
	}
	s.bus.Publish(eventbus.NodeEvent(p.ID, p.Name, status, message))
}

// Start launches the fetch and check loops until ctx is cancelled. It blocks
// until both loops have exited.
//
// Startup checks persisted nodes before refreshing sources, then checks newly fetched nodes.
func (s *Scheduler) Start(ctx context.Context) error {
	s.rootCtxMu.Lock()
	s.rootCtx = ctx
	s.rootCtxMu.Unlock()
	s.mu.Lock()
	s.startedAt = s.clock.Now()
	s.mu.Unlock()
	cfg, _ := s.configSnapshot()
	if cfg.RefreshOnStartup {
		s.jobWg.Add(1)
		go func() {
			defer s.jobWg.Done()
			if ps, err := s.store.List(ctx, allFilter()); err == nil && len(ps) > 0 {
				_ = s.runCheck(ctx, true)
			}
			if ctx.Err() != nil {
				return
			}
			_ = s.runFetch(ctx)
			if ps, err := s.store.List(ctx, allFilter()); err == nil && len(s.checkCandidates(ps, false)) > 0 {
				_ = s.runCheck(ctx)
			}
		}()
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); s.fetchLoop(ctx) }()
	go func() { defer wg.Done(); s.checkLoop(ctx) }()
	go func() { defer wg.Done(); s.reaperLoop(ctx) }()
	wg.Wait()
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	s.jobWg.Wait()
	return ctx.Err()
}

func (s *Scheduler) checkLoop(ctx context.Context) {
	s.intervalLoop(ctx, intervalCheck, func() {
		if s.IsRunning() {
			if err := s.refreshServingNodes(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warnf("check: refresh serving nodes: %v", err)
			}
		} else if s.startBackgroundJob() {
			go func() {
				defer s.jobWg.Done()
				_ = s.runCheck(ctx)
			}()
		}
	})
}

func (s *Scheduler) reaperLoop(ctx context.Context) {
	s.intervalLoop(ctx, intervalReaper, func() {
		s.runCleanup(ctx)
		removed, err := s.reapExpired(ctx)
		if err != nil {
			s.logger.Errorf("reaper: delete stale failed: %v", err)
			s.publishLog("error", "reaper: delete stale failed: "+err.Error())
		} else if removed > 0 {
			s.logger.Infof("reaper: removed %d expired nodes", removed)
			s.publishLog("info", fmt.Sprintf("reaper: removed %d expired nodes", removed))
		}
	})
}

func (s *Scheduler) reapExpired(ctx context.Context) (int, error) {
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	cfg, _ := s.configSnapshot()
	now := s.clock.Now()
	nodes, err := s.store.List(ctx, allFilter())
	if err != nil {
		return 0, err
	}
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return 0, err
	}
	manual := map[string]bool{}
	for _, src := range sources {
		if src.Type == "manual" {
			manual[src.ID] = true
		}
	}
	candidates := make([]model.Proxy, 0)
	for _, p := range nodes {
		if !store.IsStale(p, now) || p.CheckBlockReason() != "" || !s.probeable(p) || manual[p.SourceID] || p.ActiveConnections > 0 || s.activeLookup != nil && s.activeLookup(p.ID) > 0 || s.leaseLookup != nil && s.leaseLookup(p.EgressIP) > 0 {
			continue
		}
		candidates = append(candidates, p)
	}
	remote := &probe.Service{Store: s.store, Now: s.clock.Now, Parameters: cfg.ProbeParameters, OfflineCleanupGrace: time.Duration(cfg.Cleanup.OfflineGraceS) * time.Second}
	protected, err := remote.CleanupProtection(ctx, candidates)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, p := range candidates {
		if protected[p.ID] {
			continue
		}
		if err := s.store.Delete(ctx, p.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// TriggerFetch runs a fetch immediately. It is safe to call concurrently. The
// provided ctx is ignored in favor of the scheduler's own long-lived context,
// because a manual trigger comes from an HTTP handler whose request context is
// cancelled the moment the response is flushed — running the fetch under it
// would abort every source fetch mid-run.
func (s *Scheduler) TriggerFetch(_ context.Context) error {
	return s.runFetch(s.backgroundCtx())
}

// runFetch invokes the fetcher and bulk-saves the raw proxies as unchecked.
func (s *Scheduler) runFetch(ctx context.Context) error {
	if s.sourceMgr != nil && s.sourceStore != nil {
		srcs, err := s.sourceStore.ListSources(ctx)
		if err != nil {
			return err
		}
		return s.runRefreshAll(newJobID(), srcs)
	}
	if s.fetcher == nil {
		return errors.New("no fetcher")
	}
	fetchStart := s.clock.Now()
	raws, err := s.fetcher.FetchAll(ctx)
	fetchErr := err
	if err != nil {
		s.publish(Event{Type: "fetch.error", Err: err.Error()})
		s.logger.Warnf("fetch: %v", err)
		if len(raws) == 0 {
			return err
		}
	}
	ps := make([]model.Proxy, 0, len(raws))
	for _, rp := range raws {
		src := rp.Source
		ps = append(ps, s.rawToProxy(rp, src))
	}
	ps = dedupByHostPort(ps)
	if len(ps) > 0 {
		if err := s.saveFetched(ctx, ps); err != nil {
			s.publish(Event{Type: "fetch.error", Err: err.Error()})
			s.logger.Errorf("fetch: saveFetched failed: %v", err)
			s.publishLog("error", "fetch save failed: "+err.Error())
			return err
		}
	}
	if pm, ok := s.metrics.(promSchedulerMetrics); ok {
		pm.RecordFetchResult("_aggregate", s.clock.Now().Sub(fetchStart), nil)
	}
	s.publish(Event{Type: "fetch.done", Total: len(ps)})
	return fetchErr
}

// TriggerCheck starts a check run. If a run is already active it returns the
// in-flight job id and ErrAlreadyRunning. The returned job id uniquely labels
// the run for progress events. The provided ctx is ignored in favor of the
// scheduler's own long-lived context (see TriggerFetch for why).
func (s *Scheduler) TriggerCheck(_ context.Context) (string, error) {
	return s.triggerCheck(nil)
}

func (s *Scheduler) TriggerCheckNodes(_ context.Context, ids []string) (string, error) {
	if len(ids) == 0 {
		return "", errors.New("no nodes selected")
	}
	unique := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			unique[id] = true
		}
	}
	if len(unique) == 0 {
		return "", errors.New("no nodes selected")
	}
	selected := make([]string, 0, len(unique))
	for id := range unique {
		selected = append(selected, id)
	}
	sort.Strings(selected)
	return s.triggerCheck(selected)
}

func (s *Scheduler) triggerCheck(ids []string) (string, error) {
	jobID := newJobID()
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return "", context.Canceled
	}
	if s.activeJob != "" {
		id := s.activeJob
		same := slices.Equal(s.activeCheckIDs, ids)
		s.mu.Unlock()
		if !same {
			return "", ErrDifferentCheckScope
		}
		return id, ErrAlreadyRunning
	}
	s.activeJob = jobID
	s.activeCheckIDs = ids
	s.resetProgress(0)
	s.jobWg.Add(1)
	s.mu.Unlock()

	// Run in the background under the long-lived context. Progress is published
	// as batches complete (see runCheckWithJob), so the caller never blocks —
	// and the probes outlive the originating HTTP request.
	go func() {
		defer s.jobWg.Done()
		s.runCheckScopeWithJob(s.backgroundCtx(), jobID, ids, true)
	}()
	return jobID, nil
}

// ErrAlreadyRunning is returned by TriggerCheck when a run is in flight.
var ErrAlreadyRunning = errors.New("check already running")
var ErrDifferentCheckScope = errors.New("a check with a different node selection is running; wait for it to finish and retry")

// runCheck is the tick-driven entry point; it generates its own job id.
func (s *Scheduler) runCheck(ctx context.Context, force ...bool) error {
	jobID := newJobID()
	s.mu.Lock()
	if s.activeJob != "" {
		s.mu.Unlock()
		return ErrAlreadyRunning
	}
	s.activeJob = jobID
	s.activeCheckIDs = nil
	s.resetProgress(0)
	s.mu.Unlock()
	return s.runCheckWithJob(ctx, jobID, force...)
}

// runCheckWithJob lists all proxies, runs the checker, persists results, and
// publishes progress + done events. When the checker supports streaming
// (CheckWithProgress), results are persisted and progress is published in
// batches as they complete, so healthy nodes surface during the run and the
// dashboard's progress bar advances in real time instead of jumping from 0%
// to 100% at the end.
func (s *Scheduler) runCheckWithJob(ctx context.Context, jobID string, force ...bool) error {
	return s.runCheckScopeWithJob(ctx, jobID, nil, len(force) > 0 && force[0])
}

func (s *Scheduler) runCheckScopeWithJob(ctx context.Context, jobID string, ids []string, force bool) error {
	defer s.updateSourceQuality(ctx)
	defer func() {
		s.mu.Lock()
		if s.activeJob == jobID {
			s.activeJob = ""
			s.activeCheckIDs = nil
		}
		s.mu.Unlock()
	}()

	checkStart := s.clock.Now()
	var ps []model.Proxy
	var err error
	if ids == nil {
		ps, err = s.store.List(ctx, allFilter())
	} else {
		var found map[string]model.Proxy
		found, err = store.GetMany(ctx, s.store, ids)
		for _, id := range ids {
			if p, ok := found[id]; ok {
				ps = append(ps, p)
			}
		}
	}
	if err != nil {
		s.publish(Event{JobID: jobID, Type: "check.done", Err: err.Error()})
		s.logger.Errorf("check: list proxies failed: %v", err)
		s.publishLog("error", "check failed to list proxies: "+err.Error())
		return err
	}
	ps = s.checkCandidates(ps, force)
	total := len(ps)
	var initialSkipped int
	if ids != nil {
		total = len(ids)
		initialSkipped = total - len(ps)
	}
	s.resetProgress(total)
	s.setProgress(initialSkipped, 0, initialSkipped)
	s.publish(Event{JobID: jobID, Type: "check.progress", Total: total, Done: initialSkipped, Skipped: initialSkipped})

	defer s.runCleanup(ctx)
	finish := s.finishCheck

	var alive int
	skipped := initialSkipped

	// Streaming path: persist + publish per batch.
	if pc, ok := s.checker.(progressChecker); ok {
		batchSize := 50
		// streamErr captures the first error returned by the progress callback
		// (typically a BulkSave failure). CheckWithProgress's own return value
		// is the fully-checked slice, not the callback's error, so without
		// capturing it here a persistence failure on an early batch would be
		// silently swallowed and the run would publish a "check.done" that
		// looks successful while only the pre-failure batches were persisted.
		var streamErr error
		progress := func(batch []model.Proxy) error {
			for i := range batch {
				finish(&batch[i])
			}
			counts, err := s.persistCheckOutcomes(ctx, batch)
			if err != nil {
				// Remember the first failure so the terminal check.done
				// carries it; abort further batch processing by returning the
				// error to CheckWithProgress.
				if streamErr == nil {
					streamErr = err
				}
				return err
			}
			alive += counts.healthy
			skipped += counts.skipped
			s.addProgress(len(batch), alive, skipped)
			s.publish(Event{
				JobID: jobID,
				Type:  "check.progress",
				Total: total,
				Done:  s.progressDone(),
				Alive: alive, Skipped: skipped,
			})
			return nil
		}
		_ = pc.CheckWithProgress(ctx, ps, progress, batchSize)
		if streamErr == nil {
			streamErr = ctx.Err()
		}
		if streamErr != nil {
			s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Alive: alive, Skipped: skipped, Done: s.progressDone(), Err: streamErr.Error()})
			s.logger.Errorf("check: batch persist failed: %v", streamErr)
			s.publishLog("error", "check persist failed: "+streamErr.Error())
		} else {
			s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Alive: alive, Skipped: skipped, Done: s.progressDone()})
		}
		if pm, ok := s.metrics.(promSchedulerMetrics); ok {
			pm.RecordCheckResult(s.clock.Now().Sub(checkStart), alive, max(0, s.progressDone()-skipped))
		}
		if s.afterCheck != nil {
			s.afterCheck(jobID, alive)
		}
		return streamErr
	}

	// Fallback: non-streaming checker (tests). Check all, then persist once.
	checked := s.checker.Check(ctx, ps)
	if err := ctx.Err(); err != nil {
		s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Err: err.Error()})
		return err
	}
	for i := range checked {
		finish(&checked[i])
	}
	counts, err := s.persistCheckOutcomes(ctx, checked)
	if err != nil {
		s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Err: err.Error()})
		s.logger.Errorf("check: persist failed: %v", err)
		s.publishLog("error", "check persist failed: "+err.Error())
		return err
	}
	alive, skipped = counts.healthy, counts.skipped+initialSkipped
	s.setProgress(len(checked)+initialSkipped, alive, skipped)
	s.publish(Event{JobID: jobID, Type: "check.progress", Total: total, Done: s.progressDone(), Alive: alive, Skipped: skipped})
	s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Done: s.progressDone(), Alive: alive, Skipped: skipped})
	if pm, ok := s.metrics.(promSchedulerMetrics); ok {
		pm.RecordCheckResult(s.clock.Now().Sub(checkStart), alive, max(0, s.progressDone()-skipped))
	}
	if s.afterCheck != nil {
		s.afterCheck(jobID, alive)
	}
	return nil
}

func (s *Scheduler) finishCheck(p *model.Proxy) {
	if p.CheckSkipped != "" {
		return
	}
	now := s.clock.Now()

	oldStatus := string(p.Status)
	p.Status = deriveStatus(*p)
	if p.LastCheck.IsZero() {
		p.LastCheck = now
	}
	if p.Alive {
		p.ProbeFailureStreak = 0
		p.ProbeFailureSince = time.Time{}
		p.LastSuccessAt = now
		p.SuccessCount++
	} else {
		p.LastFailureAt = now
		p.FailureCount++
		p.ProbeFailureStreak++
		if p.ProbeFailureSince.IsZero() {
			p.ProbeFailureSince = p.LastCheck
		}
	}
	p.ScheduleNextCheck(s.currentInterval(intervalCheck))
	newStatus := string(p.Status)
	if newStatus != oldStatus && oldStatus != "" {
		msg := "node " + p.ID + " status " + oldStatus + " -> " + newStatus
		s.publishNodeEvent(p, newStatus, msg)
	}
}

func (s *Scheduler) refreshServingNodes(ctx context.Context) error {
	nodes, err := s.store.List(ctx, allFilter())
	if err != nil {
		return err
	}
	candidates := s.checkCandidates(nodes, false)
	serving := candidates[:0]
	for _, p := range candidates {
		if p.Alive {
			serving = append(serving, p)
		}
	}
	if len(serving) == 0 {
		return nil
	}
	if pc, ok := s.checker.(progressChecker); ok {
		var persistErr error
		pc.CheckWithProgress(ctx, serving, func(batch []model.Proxy) error {
			for i := range batch {
				s.finishCheck(&batch[i])
			}
			persistErr = s.persistCheckedBatch(ctx, batch)
			return persistErr
		}, 50)
		if persistErr != nil {
			return persistErr
		}
		return ctx.Err()
	}
	checked := s.checker.Check(ctx, serving)
	for i := range checked {
		s.finishCheck(&checked[i])
	}
	return s.persistCheckedBatch(ctx, checked)
}

// persistCheckedBatch writes a completed check batch back to the store safely.
//
// A check run lists a full Proxy snapshot, probes it (which can take minutes on
// a large pool), then persists the results. Saving that stale snapshot wholesale
// clobbered any operator edit made during the run — a disable, blacklist, rename,
// credential change, TTL refresh or delete — and re-upserted deleted IDs, so a
// node removed mid-check came back. Instead we re-read each node's CURRENT record
// and copy only the health fields the checker owns onto it, so operator edits
// win:
//   - a node deleted during the run (Get → ErrNotFound) is skipped, not
//     resurrected;
//   - a node whose config changed during the run (ConfigHash differs from the
//     probed snapshot) keeps its record untouched — the probe result is stale
//     and must not overwrite a new credential/transport set;
//   - otherwise health fields are merged onto the current record, preserving
//     Enabled / Name / Tags / traffic counters and the operator's blacklist or
//     disable marker (Status is re-derived from the current record).
func (s *Scheduler) persistCheckedBatch(ctx context.Context, checked []model.Proxy) error {
	_, err := s.persistCheckOutcomes(ctx, checked)
	return err
}

type checkOutcomes struct{ healthy, skipped int }

func (s *Scheduler) persistCheckOutcomes(ctx context.Context, checked []model.Proxy) (checkOutcomes, error) {
	counts := checkOutcomes{}
	if len(checked) == 0 {
		return counts, nil
	}
	// Shared with fetch and API edits; hold across the entire read-modify-write.
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	ids := make([]string, len(checked))
	for i := range checked {
		ids[i] = checked[i].ID
	}
	current, err := store.GetMany(ctx, s.store, ids)
	if err != nil {
		return checkOutcomes{}, err
	}
	out := make([]model.Proxy, 0, len(checked))
	var recovered []string
	for i := range checked {
		c := &checked[i]
		cur, ok := current[c.ID]
		if !ok {
			counts.skipped++
			// Operator deleted the node while it was being probed; a check result
			// must never resurrect it.
			continue
		}
		// The probe ran against the snapshot's config. If the stored config has
		// changed since, the result describes the old config and is discarded.
		curHash := model.ConfigHashOf(cur)
		probedHash := model.ConfigHashOf(*c)
		if c.CheckSkipped != "" {
			if curHash == probedHash && cur.MergeSkippedCheck(*c) {
				cur.NextCheckAt = c.Observation.CheckedAt.Add(s.currentInterval(intervalCheck))
				out = append(out, cur)
			}
			counts.skipped++
			continue
		}
		if curHash != probedHash || cur.LastCheck.After(c.LastCheck) || cur.Observation != nil && cur.Observation.CheckedAt.After(c.LastCheck) {
			counts.skipped++
			continue
		}
		merged := mergeCheckResult(cur, *c)
		if scorer, ok := s.checker.(interface {
			ScoreQuality(context.Context, *model.Proxy)
		}); ok && merged.Alive {
			scorer.ScoreQuality(ctx, &merged)
		}
		if !cur.LastCheck.After(c.LastCheck) {
			merged.ScheduleNextCheck(s.currentInterval(intervalCheck))
		}
		if cur.AutoBlacklisted && !merged.AutoBlacklisted && merged.Status == model.StatusHealthy {
			recovered = append(recovered, cur.ID)
		}
		if merged.Alive {
			counts.healthy++
		}
		out = append(out, merged)
	}
	if len(out) == 0 {
		return counts, nil
	}
	if err := s.store.BulkSave(ctx, out); err != nil {
		return checkOutcomes{}, err
	}
	if s.metrics != nil {
		for _, id := range recovered {
			s.metrics.ResetFailStreak(id)
		}
	}
	return counts, nil
}

// mergeCheckResult copies the checker-owned health fields from checked onto the
// current stored record cur, leaving operator/config-owned fields (Enabled, Name,
// Tags, credentials, host/port/scheme, transport, traffic counters) untouched.
// Status is re-derived from the merged record so an operator disable survives
// while a successful probe of a blacklisted node still auto-recovers.
func mergeCheckResult(cur, checked model.Proxy) model.Proxy {
	if cur.LastCheck.After(checked.LastCheck) || cur.Observation != nil && cur.Observation.CheckedAt.After(checked.LastCheck) {
		return cur
	}
	cur.Observation = checked.Observation
	cur.Scenarios = checked.Scenarios
	cur.AnonymityValidUntil = checked.AnonymityValidUntil
	cur.RecordStability(checked.LastCheck, checked.Alive)
	cur.Alive = checked.Alive
	cur.HealthExpiresAt = checked.HealthExpiresAt
	cur.NextCheckAt = checked.NextCheckAt
	cur.LatencyMs = checked.LatencyMs
	cur.SpeedKBps = checked.SpeedKBps
	cur.Anonymity = checked.Anonymity
	cur.AnonymityEvidence = checked.AnonymityEvidence
	cur.LastCheck = checked.LastCheck
	if checked.LastSeen.After(cur.LastSeen) {
		cur.LastSeen = checked.LastSeen
	}
	if checked.LastSuccessAt.After(cur.LastSuccessAt) {
		cur.LastSuccessAt = checked.LastSuccessAt
	}
	if checked.LastFailureAt.After(cur.LastFailureAt) {
		cur.LastFailureAt = checked.LastFailureAt
	}
	if checked.Alive {
		cur.SuccessCount++
		cur.ProbeFailureStreak = 0
		cur.ProbeFailureSince = time.Time{}
	} else {
		cur.FailureCount++
		cur.ProbeFailureStreak++
		if cur.ProbeFailureSince.IsZero() {
			cur.ProbeFailureSince = cur.LastCheck
		}
	}
	cur.LatestError = checked.LatestError
	cur.Country = checked.Country
	cur.CountryName = checked.CountryName
	cur.Region = checked.Region
	cur.EgressIP = checked.EgressIP
	cur.IPQualityScore = checked.IPQualityScore
	cur.IPQualityType = checked.IPQualityType
	cur.IPQualityStatus = checked.IPQualityStatus
	cur.ASN = checked.ASN
	cur.ASOrg = checked.ASOrg
	// ExpiresAt is list-time state the checker never sets: checked carries the
	// TTL the node had when the check snapshot was taken. Copying it verbatim
	// would roll back a TTL extension a concurrent fetch committed in the
	// meantime, so only ever advance it. A zero cur.ExpiresAt means the node
	// never expires (manual nodes; NodeTTL unset) — an even stronger guarantee
	// than any finite expiry, so it is never narrowed either.
	if !cur.ExpiresAt.IsZero() && checked.ExpiresAt.After(cur.ExpiresAt) {
		cur.ExpiresAt = checked.ExpiresAt
	}
	if !cur.Enabled {
		cur.Status = model.StatusDisabled
	} else {
		cur.Status = deriveStatus(cur)
		if cur.Status == model.StatusHealthy {
			cur.AutoBlacklisted = false
			cur.QuarantinedUntil = time.Time{}
		}
	}
	return cur
}

// resetProgress zeroes the in-flight counters and records the total.
func (s *Scheduler) resetProgress(total int) {
	s.progMu.Lock()
	s.progDone = 0
	s.progTotal = total
	s.progAlive = 0
	s.progUnhealthy = 0
	s.progSkipped = 0
	s.progMu.Unlock()
}

// addProgress records the completion of n more nodes with the running alive
// total, publishing the unhealthy count as the complement.
func (s *Scheduler) addProgress(n, alive int, skipped ...int) {
	s.progMu.Lock()
	s.progDone += n
	s.progAlive = alive
	if len(skipped) > 0 {
		s.progSkipped = skipped[0]
	}
	s.progUnhealthy = s.progDone - alive - s.progSkipped
	s.progMu.Unlock()
}

// setProgress sets the final totals.
func (s *Scheduler) setProgress(done, alive int, skipped ...int) {
	s.progMu.Lock()
	s.progDone = done
	s.progAlive = alive
	if len(skipped) > 0 {
		s.progSkipped = skipped[0]
	}
	s.progUnhealthy = done - alive - s.progSkipped
	s.progMu.Unlock()
}

func (s *Scheduler) progressDone() int {
	s.progMu.Lock()
	defer s.progMu.Unlock()
	return s.progDone
}

// Progress returns the in-flight check job's progress, computed from the live
// counters. jobID is the active job id ("" when idle).
func (s *Scheduler) Progress() (jobID string, done, total, healthy, unhealthy int) {
	s.mu.Lock()
	jobID = s.activeJob
	s.mu.Unlock()
	s.progMu.Lock()
	done = s.progDone
	total = s.progTotal
	healthy = s.progAlive
	unhealthy = s.progUnhealthy
	s.progMu.Unlock()
	return
}

// deriveStatus preserves operator choices and requires a post-cooldown probe for recovery.
func deriveStatus(p model.Proxy) model.NodeStatus {
	if p.Status == model.StatusDisabled || !p.Enabled {
		return model.StatusDisabled
	}
	if p.Status == model.StatusBlacklisted && (!p.AutoBlacklisted || !p.Alive || time.Now().Before(p.QuarantinedUntil) || p.LastCheck.Before(p.QuarantinedUntil)) {
		return model.StatusBlacklisted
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

// backgroundCtx returns the scheduler's long-lived context for manual triggers.
// It is the context Start received (the app's root, cancelled on shutdown) when
// the scheduler was started; otherwise it falls back to context.Background() so
// tests that never call Start still work. Manual triggers MUST run under this,
// not a per-HTTP-request context, because the request context is cancelled when
// the handler returns — and a check/fetch running under a cancelled context
// aborts every probe mid-run, marking every node dead.
func (s *Scheduler) backgroundCtx() context.Context {
	s.rootCtxMu.Lock()
	defer s.rootCtxMu.Unlock()
	if s.rootCtx != nil {
		return s.rootCtx
	}
	// First manual trigger before Start: use a plain Background context. A
	// later Start overwrites rootCtx with the app's cancellable root.
	s.rootCtx = context.Background()
	return s.rootCtx
}

// RefreshSource runs a single source's fetcher by id, bulk-saves the parsed
// nodes, and updates the source's runtime state (lastRefresh / nodeCount /
// lastError / quality). Returns the job id and an error. When no source
// manager is configured it returns an error. The provided ctx is ignored in
// favor of the scheduler's long-lived context (see TriggerFetch).
func (s *Scheduler) RefreshSource(_ context.Context, id string) (string, error) {
	ctx := s.backgroundCtx()
	if s.sourceMgr == nil {
		return "", errors.New("no source manager")
	}
	job, owner, err := s.beginSourceRefresh(ctx, id)
	if err != nil {
		return "", err
	}
	if !owner {
		select {
		case <-ctx.Done():
			return job.id, ctx.Err()
		case <-job.done:
			return job.id, job.err
		}
	}
	return job.id, s.runSourceRefresh(ctx, id, job)
}

func (s *Scheduler) runSourceRefresh(ctx context.Context, id string, job *sourceRefreshJob) error {
	var err error
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case s.sourceSlots <- struct{}{}:
		err = s.refreshSource(ctx, id, job.id)
		<-s.sourceSlots
	}
	s.finishSourceRefresh(id, job, err)
	return err
}

func (s *Scheduler) refreshSource(ctx context.Context, id, jobID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var src store.Source
	if s.sourceStore != nil {
		got, err := s.sourceStore.GetSource(ctx, id)
		if err != nil {
			return err
		}
		if !got.Enabled {
			return ErrSourceDisabled
		}
		src = got
	}
	s.publish(Event{JobID: jobID, Type: "fetch.start", Source: src.Name, SourceID: id})
	fetchStart := s.clock.Now()
	raws, err := s.sourceMgr.FetchSource(ctx, id)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	yield := store.SourceYield{Parsed: len(raws)}
	ps := make([]model.Proxy, 0, len(raws))
	if err == nil {
		for _, rp := range raws {
			if s.sourceStore != nil {
				rp.SourceID = id
			}
			ps = append(ps, s.rawToProxy(rp, src.Name))
		}
		ps = dedupByHostPort(ps)
		yield.Duplicate = len(raws) - len(ps)
		if len(ps) > 0 {
			err = s.saveFetchedMeasured(ctx, ps, &yield)
		}
	}
	now := s.clock.Now()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.sourceStore != nil {
		fallback := s.currentInterval(intervalFetch)
		saveErr := s.sourceStore.UpdateSource(ctx, id, func(current *store.Source) error {
			current.LastRefresh = now
			current.NextRefresh = now.Add(current.EffectiveRefreshInterval(fallback))
			if err != nil {
				current.LastError = err.Error()
				current.ConsecutiveErrors++
				current.Quality = "poor"
			} else {
				current.LastError = ""
				current.ConsecutiveErrors = 0
				yield.At = now
				current.LastYield = yield
				current.NodeCount = len(ps)
				current.Quality = sourceQuality(current.HealthyCount, current.CheckedCount)
			}
			src = *current
			return nil
		})
		err = errors.Join(err, saveErr)
	}
	if pm, ok := s.metrics.(promSchedulerMetrics); ok {
		pm.RecordFetchResult(src.Name, now.Sub(fetchStart), err)
	}
	if err != nil {
		s.publish(Event{JobID: jobID, Type: "fetch.error", Err: err.Error(), Source: src.Name, SourceID: id})
		s.logger.Errorf("refresh source %s: %v", src.Name, err)
		s.publishLog("error", "source "+src.Name+" refresh failed: "+err.Error())
		return err
	}
	s.publish(Event{JobID: jobID, Type: "fetch.done", Total: len(ps), Source: src.Name, SourceID: id})
	return nil
}

// RefreshAll starts an asynchronous batch and returns its aggregate job ID.
// Each source shares the global concurrency limit and any already-running job.
func (s *Scheduler) RefreshAll(_ context.Context) (string, error) {
	if s.sourceStore == nil {
		return "", errors.New("no source store")
	}
	jobID := newJobID()
	srcs, err := s.sourceStore.ListSources(s.backgroundCtx())
	if err != nil {
		return jobID, err
	}
	if !s.startBackgroundJob() {
		return "", context.Canceled
	}
	go func() {
		defer s.jobWg.Done()
		_ = s.runRefreshAll(jobID, srcs)
	}()
	return jobID, nil
}

// runRefreshAll refreshes the enabled sources concurrently under the scheduler's
// background context. Each per-source refresh publishes its own fetch.done /
// fetch.error event; this goroutine emits a final aggregate fetch.done when all
// complete.
func (s *Scheduler) runRefreshAll(jobID string, srcs []store.Source) error {
	ctx := s.backgroundCtx()
	started := s.clock.Now()
	var enabled []store.Source
	for _, src := range srcs {
		if src.Enabled && src.Type != "manual" {
			enabled = append(enabled, src)
		}
	}
	errs := make([]error, len(enabled))
	var wg sync.WaitGroup
	s.publish(Event{JobID: jobID, Type: "fetch.start", Total: len(enabled)})
	for i, src := range enabled {
		wg.Add(1)
		go func(i int, src store.Source) {
			defer wg.Done()
			_, errs[i] = s.RefreshSource(ctx, src.ID)
		}(i, src)
	}
	wg.Wait()
	err := errors.Join(errs...)
	if pm, ok := s.metrics.(promSchedulerMetrics); ok {
		pm.RecordFetchResult("_aggregate", s.clock.Now().Sub(started), err)
	}
	s.publish(Event{JobID: jobID, Type: "fetch.done", Total: len(enabled)})
	return err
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
	_ Checker         = (*checker.Checker)(nil)
	_ progressChecker = (*checker.Checker)(nil)
)

func (s *Scheduler) checkCandidates(nodes []model.Proxy, force bool) []model.Proxy {
	now := s.clock.Now()
	var healthy, pending, retry []model.Proxy
	for _, p := range nodes {
		if !p.Enabled || p.Status == model.StatusDisabled || (p.Status == model.StatusBlacklisted && !p.AutoBlacklisted) {
			continue
		}
		if !p.ExpiresAt.IsZero() && p.ExpiresAt.Before(now) {
			continue
		}
		if now.Before(p.QuarantinedUntil) {
			continue
		}
		if !force && now.Before(p.NextCheckAt) {
			continue
		}
		if !s.probeable(p) {
			continue
		}
		switch {
		case p.Alive:
			healthy = append(healthy, p)
		case p.LastCheck.IsZero():
			pending = append(pending, p)
		default:
			retry = append(retry, p)
		}
	}
	return append(append(healthy, pending...), retry...)
}

func (s *Scheduler) probeable(p model.Proxy) bool {
	if c, ok := s.checker.(interface{ Probeable(model.Proxy) bool }); ok {
		return c.Probeable(p)
	}
	return proxydial.Probeable(p)
}

func sourceQuality(healthy, checked int) string {
	if checked == 0 {
		return "unknown"
	}
	ratio := float64(healthy) / float64(checked)
	switch {
	case ratio >= 0.8:
		return "excellent"
	case ratio >= 0.5:
		return "good"
	case ratio >= 0.1:
		return "fair"
	default:
		return "poor"
	}
}

func (s *Scheduler) updateSourceQuality(ctx context.Context) {
	if s.sourceStore == nil {
		return
	}
	nodes, err := s.store.List(ctx, allFilter())
	if err != nil {
		return
	}
	type counts struct{ associated, checked, healthy, scored, high int }
	srcs, err := s.sourceStore.ListSources(ctx)
	if err != nil {
		return
	}
	byName := make(map[string][]string)
	for _, src := range srcs {
		byName[src.Name] = append(byName[src.Name], src.ID)
	}
	bySource := make(map[string]counts)
	for _, p := range nodes {
		discoveries := p.DiscoverySources()
		if len(discoveries) == 0 && len(byName[p.Source]) == 1 {
			discoveries = append(discoveries, model.SourceDiscovery{ID: byName[p.Source][0]})
		}
		for _, d := range discoveries {
			c := bySource[d.ID]
			c.associated++
			if !p.LastCheck.IsZero() && p.CheckBlockReason() == "" && s.probeable(p) {
				c.checked++
			}
			if p.Enabled && s.probeable(p) && p.HealthFresh(s.clock.Now()) && p.CurrentStatus() == model.StatusHealthy {
				c.healthy++
				if p.IPQualityStatus == "evaluated" {
					c.scored++
					if p.IPQualityScore >= 80 {
						c.high++
					}
				}
			}
			bySource[d.ID] = c
		}
	}
	for _, src := range srcs {
		c := bySource[src.ID]
		if err := s.sourceStore.UpdateSource(ctx, src.ID, func(current *store.Source) error {
			current.AssociatedCount, current.ScoredCount, current.HighQualityCount = c.associated, c.scored, c.high
			current.QualityUpdatedAt = s.clock.Now()
			current.CheckedCount = c.checked
			current.HealthyCount = c.healthy
			current.Quality = sourceQuality(c.healthy, c.checked)
			return nil
		}); err != nil && !errors.Is(err, store.ErrSourceNotFound) {
			s.logger.Warnf("source quality %s: %v", src.Name, err)
		}
	}
}
