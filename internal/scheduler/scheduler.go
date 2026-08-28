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
	"sort"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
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
	JobID  string
	Type   string // "check.progress" | "check.done" | "fetch.start" | "fetch.done" | "fetch.error"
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
	mu        sync.Mutex
	activeJob string // job id of an in-flight check, "" when idle

	// saveMu serializes saveFetched's read-modify-write of the store.
	// RefreshAll refreshes sources concurrently, and each calls saveFetched
	// with only its own source's nodes. Without a lock, two concurrent
	// refreshes for the same host:port under different schemes both read the
	// store before either writes, so neither sees the other's fresh node and
	// both persist — leaving a cross-protocol duplicate that never converges.
	// Holding this mutex for the duration makes the List→dedup→BulkSave→Delete
	// sequence atomic, so the cross-protocol collision is resolved exactly once.
	saveMu sync.Mutex

	// progress of the in-flight check job; read by check-active. Guarded by
	// progMu. Reset at the start of each run.
	progMu        sync.Mutex
	progDone      int
	progTotal     int
	progAlive     int
	progUnhealthy int

	subs   map[chan Event]struct{}
	subsMu sync.RWMutex

	// rootCtx is the long-lived background context manual triggers
	// (TriggerCheck / RefreshSource / RefreshAll) run under. It must NOT be the
	// per-request context the API passes in, because that is cancelled the moment
	// the HTTP handler returns — which would abort every in-flight probe mid-run
	// and mark every node dead. It is set in Start, or lazily to
	// context.Background() on first trigger when Start was never called (tests).
	rootCtx   context.Context
	rootCtxMu sync.Mutex

	// jobWg tracks TriggerCheck-spawned runCheckWithJob goroutines so Start's
	// shutdown path waits for any in-flight manual check before returning.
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

// UpdateConfig atomically replaces the scheduler's config under s.mu. It is
// the hot-reload entry point called from the API's config-save hook: changing
// FetchInterval/CheckInterval/ReaperInterval/NodeTTL/RefreshOnStartup via PUT
// /api/config lands here without a process restart. The three loops detect the
// interval change on their next tick and Stop()+rebuild their tickers via
// s.clock.NewTicker (reaper → 0 exits its loop), so the new cadence takes
// effect within one tick of the change rather than waiting until a restart.
//
// NodeTTL takes effect on the next fetch (saveFetched snapshots it under s.mu
// at the top of each run). RefreshOnStartup only affects the startup kick in
// Start, so updating it post-start is a no-op until the next Start; that is
// fine — RefreshOnStartup is a boot-time policy, not a tunable.
func (s *Scheduler) UpdateConfig(cfg Config) {
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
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

// saveFetched persists a freshly-fetched batch of proxies WITHOUT clobbering
// the check/lifecycle state of nodes already in the store. Re-fetching a source
// (periodic fetch, refresh-on-startup, manual refresh-all) produces a fresh
// Proxy per ID with Alive=false, SuccessCount=0, LastCheck=zero; a naive
// BulkSave overwrites the existing record and silently throws away a node's
// accumulated health, latency, country, success/failure history and traffic
// counters — so a check run that marked ~200 nodes healthy gets erased the
// moment the fetch loop ticks again, which is why the pool's usable count
// always looks tiny relative to the total.
//
// For each fetched node we look up the existing record by ID; when present we
// keep every field the checker/entry layer owns (Alive, Status, LatencyMs,
// SpeedKBps, Anonymity, LastCheck, LastSeen, CreatedAt, SuccessCount,
// FailureCount, LastSuccessAt, LastFailureAt, LatestError, Country,
// CountryName, Region, UploadTotal, DownloadTotal, ActiveConnections, Enabled)
// and only refresh the source-material fields (Source, Raw, Username, Password,
// Name, Transport). A node the fetcher no longer returns is left untouched
// (stale pruning is handled by reaperLoop based on ExpiresAt).
// schemePriority ranks schemes for host:port dedup — when the same IP:port is
// offered under several protocols, only the highest-priority one is kept so the
// pool never tests the same endpoint twice just because it advertised multiple
// schemes. Encrypted/forwarding protocols beat SOCKS beat plain HTTP: a node
// speaking ss/trojan/vmess is harder to block and more anonymous than the same
// address running an open HTTP proxy, and socks5 beats socks4 because SOCKS4
// can't do DNS or UDP.
func schemePriority(scheme string) int {
	switch scheme {
	case model.SchemeSS, model.SchemeTrojan, model.SchemeVMess, model.SchemeHysteria2, model.SchemeAnyTLS, model.SchemeVLESS, model.SchemeTUIC:
		return 4
	case model.SchemeSocks5:
		return 3
	case model.SchemeSocks4:
		return 2
	case model.SchemeHTTPS:
		return 1
	default: // http and anything unknown
		return 0
	}
}

// dedupByHostPort collapses fresh so each distinct node CONFIG appears at most
// once, keeping the highest-priority scheme per config (see schemePriority). The
// dedup key is the node's ConfigHash (SHA-256 over Host, Port, Scheme, Username,
// Password, Transport) rather than the raw host:port, so two nodes that share
// the same IP:port but differ in credentials or transport options are kept as
// distinct entries, while two nodes with the same config but different display
// Name/Raw/Tags/Source collapse to one. When two entries share the same
// ConfigHash (same scheme by construction), the first one wins so source
// ordering stays stable. This is the pool's cross-protocol dedup gate: it runs
// before saveFetched so the store never accumulates redundant records for the
// same config that would each be re-checked every cycle.
//
// As a side effect, each kept node's ConfigHash field is stamped with the
// computed hash so saveFetched (and any later consumer) can reuse it without
// recomputing. Dropped nodes are left untouched (their ConfigHash is whatever it
// was before).
func dedupByHostPort(fresh []model.Proxy) []model.Proxy {
	if len(fresh) <= 1 {
		// Even for the trivial case, fill ConfigHash so downstream code never
		// sees an empty hash on a node that went through the dedup gate.
		for i := range fresh {
			if fresh[i].ConfigHash == "" {
				fresh[i].ConfigHash = model.ConfigHashOf(fresh[i])
			}
		}
		return fresh
	}
	type pick struct {
		index int
		prio  int
	}
	best := make(map[string]pick, len(fresh))
	for i := range fresh {
		p := &fresh[i]
		h := p.ConfigHash
		if h == "" {
			h = model.ConfigHashOf(*p)
		}
		pr := schemePriority(p.Scheme)
		cur, ok := best[h]
		if !ok || pr > cur.prio {
			best[h] = pick{index: i, prio: pr}
		}
	}
	out := make([]model.Proxy, 0, len(best))
	// Preserve original input order for stable source attribution.
	idxByIDx := make([]int, 0, len(best))
	for _, pk := range best {
		idxByIDx = append(idxByIDx, pk.index)
	}
	sort.Ints(idxByIDx)
	for _, i := range idxByIDx {
		// Stamp the config hash onto the kept node so saveFetched can group by
		// p.ConfigHash without recomputing the SHA-256 for every fresh node.
		if fresh[i].ConfigHash == "" {
			fresh[i].ConfigHash = model.ConfigHashOf(fresh[i])
		}
		out = append(out, fresh[i])
	}
	return out
}

func (s *Scheduler) saveFetched(ctx context.Context, fresh []model.Proxy) error {
	if len(fresh) == 0 {
		return nil
	}
	// Snapshot NodeTTL once under s.mu so a concurrent UpdateConfig cannot
	// stamp half the batch with the old TTL and half with the new. The value
	// is a Duration (a value type), so reading it here is enough — saveFetched
	// never re-reads s.cfg.NodeTTL below.
	nodeTTL := s.snapshotNodeTTL()
	// Serialize against concurrent refreshes so the cross-protocol collision
	// on a shared host:port is resolved against a consistent store snapshot,
	// not one each concurrent caller raced to read.
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	existing, err := s.store.List(ctx, store.Filter{})
	if err != nil {
		// Fall back to a plain save so a store that can't List still ingests.
		return s.store.BulkSave(ctx, fresh)
	}
	idx := make(map[string]model.Proxy, len(existing))
	for _, p := range existing {
		idx[p.ID] = p
	}
	// Cross-source dedup against the store. dedupByHostPort collapsed fresh
	// to one node per distinct CONFIG (ConfigHash), but a source fetched earlier
	// this cycle (or a previous cycle) may already hold the SAME config under a
	// different stored record (e.g. the same node re-advertised by a second
	// source with a different Name). We resolve the cross-source collision here
	// so each ConfigHash has exactly one stored record:
	//   - If a fresh node's config already has a HIGHER-priority stored node
	//     (a sibling not in this fresh batch — only possible when the stored
	//     record was written by an older code path that did not set ConfigHash,
	//     so we recompute on read), the fresh node is superseded → skip it
	//     (don't persist). This is the case the orphan-deletion step can't
	//     handle: a low-priority fetch must not evict a known-good high-priority
	//     node, and it must not add a redundant low-priority record next to it
	//     either, so the only correct action is to drop the fresh low-priority
	//     node.
	//   - If the fresh node's scheme is higher-or-equal priority than a stored
	//     sibling not in this batch, the stored sibling is an orphan → delete
	//     it, and keep the fresh node.
	// Note: under ConfigHash dedup, siblings (same hash) share the same scheme
	// by construction (Scheme is part of the hash), so sprio == fprio is the
	// common case — the stored node's preserved check/lifecycle state wins on a
	// tie (skip the fresh duplicate), and orphans arise only from legacy
	// records whose ConfigHash was not stamped on write.
	byConfigHash := make(map[string][]model.Proxy, len(existing))
	for _, p := range existing {
		h := p.ConfigHash
		if h == "" {
			h = model.ConfigHashOf(p)
		}
		byConfigHash[h] = append(byConfigHash[h], p)
	}
	var orphans []string
	kept := make(map[string]struct{}, len(fresh))
	for i := range fresh {
		kept[fresh[i].ID] = struct{}{}
	}
	skip := make(map[string]struct{}, len(fresh))
	for i := range fresh {
		f := &fresh[i]
		h := f.ConfigHash
		if h == "" {
			h = model.ConfigHashOf(*f)
		}
		fprio := schemePriority(f.Scheme)
		for _, sib := range byConfigHash[h] {
			if sib.ID == f.ID {
				continue
			}
			if _, stillKept := kept[sib.ID]; stillKept {
				continue // same batch, already resolved by dedupByHostPort
			}
			sprio := schemePriority(sib.Scheme)
			if sprio > fprio {
				// A higher-priority stored node already owns this config;
				// don't add the lower-priority fresh node alongside it.
				skip[f.ID] = struct{}{}
			} else if sprio < fprio {
				// The fresh node supersedes this strictly-lower-priority stored
				// sibling → it is an orphan to delete, and the fresh node
				// takes over the config.
				orphans = append(orphans, sib.ID)
			}
			// On a TIE (sprio == fprio) the stored sibling and the fresh node
			// are the same scheme by definition of schemePriority; dedupByHostPort
			// already resolved same-batch ties (first-wins), and a stored sibling
			// that survived prior cycles is the already-persisted owner. Evicting
			// it on a tie would discard the stored node's preserved check state
			// (latency/speed/last-check/counts) every re-fetch, so on a tie we
			// keep the stored node and skip the fresh duplicate instead.
			if sprio == fprio {
				skip[f.ID] = struct{}{}
			}
		}
	}
	for i := range fresh {
		f := &fresh[i]
		old, ok := idx[f.ID]
		if !ok {
			// genuinely new node: keep DefaultRawToProxy's defaults, but stamp
			// an expiry when NodeTTL is configured so the reaper can age it
			// out later. Manual nodes never expire (DefaultRawToProxy leaves
			// ExpiresAt zero and we respect that here).
			if nodeTTL > 0 && f.Source != "manual" {
				f.ExpiresAt = s.clock.Now().Add(nodeTTL)
			}
			continue
		}
		// Preserve check/lifecycle/traffic state; refresh source-material only.
		f.Alive = old.Alive
		f.Status = old.Status
		f.LatencyMs = old.LatencyMs
		f.SpeedKBps = old.SpeedKBps
		f.Anonymity = old.Anonymity
		f.LastCheck = old.LastCheck
		f.LastSeen = old.LastSeen
		f.CreatedAt = old.CreatedAt
		f.SuccessCount = old.SuccessCount
		f.FailureCount = old.FailureCount
		f.LastSuccessAt = old.LastSuccessAt
		f.LastFailureAt = old.LastFailureAt
		f.LatestError = old.LatestError
		f.Country = old.Country
		f.CountryName = old.CountryName
		f.Region = old.Region
		f.UploadTotal = old.UploadTotal
		f.DownloadTotal = old.DownloadTotal
		f.ActiveConnections = old.ActiveConnections
		f.Enabled = old.Enabled
		// Offline IP-quality scoring + identity metadata is computed once after
		// liveness (internal/ipquality) and is expensive to re-derive, and the
		// node's Name / operator Tags are UI-side edits — none of these come from
		// the source material a fetch refreshes, so they must survive a re-fetch
		// the same way check/lifecycle state does.
		f.IPQualityScore = old.IPQualityScore
		f.IPQualityType = old.IPQualityType
		f.ASN = old.ASN
		f.ASOrg = old.ASOrg
		f.Name = old.Name
		f.Tags = old.Tags
		// If the fetcher brought no transport metadata, keep the previous one so
		// a Clash/v2 node doesn't lose its ws/grpc/tls options on re-fetch.
		if f.Transport == nil {
			f.Transport = old.Transport
		}
		// Refresh the expiry deadline so a node the source keeps re-advertising
		// stays alive. Manual nodes keep a zero ExpiresAt (never expire) and a
		// zero NodeTTL disables the whole mechanism — in both cases we preserve
		// whatever ExpiresAt the stored record already had.
		if nodeTTL > 0 && f.Source != "manual" {
			f.ExpiresAt = s.clock.Now().Add(nodeTTL)
		} else {
			f.ExpiresAt = old.ExpiresAt
		}
	}
	// Drop fresh nodes superseded by a higher-priority stored sibling (see the
	// skip-set computation above) so we never persist a low-priority record
	// alongside the high-priority owner of the same endpoint.
	toSave := fresh[:0:0]
	if len(skip) == 0 {
		toSave = fresh
	} else {
		toSave = make([]model.Proxy, 0, len(fresh)-len(skip))
		for i := range fresh {
			if _, dropped := skip[fresh[i].ID]; dropped {
				continue
			}
			toSave = append(toSave, fresh[i])
		}
	}
	if len(toSave) == 0 {
		// Everything was superseded; still delete any orphans below.
	} else if err := s.store.BulkSave(ctx, toSave); err != nil {
		return err
	}
	// Drop the cross-protocol orphans identified above. Failures are
	// non-fatal: a missed delete just leaves a redundant record to retry next
	// cycle, and the healthy node we kept is already persisted.
	for _, id := range orphans {
		_ = s.store.Delete(ctx, id)
	}
	return nil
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
		case "fetch.start":
			s.bus.Publish(eventbus.FetchStart(ev.Source, ev.JobID, ev.Total))
		case "fetch.error":
			// Publish as a fetch.error event (not a log) so the frontend's
			// source-card onFetch handler can attribute the failure to the
			// source and show its error toast + stop the refresh animation.
			s.bus.Publish(eventbus.FetchError(ev.Source, ev.JobID, ev.Err))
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
// On startup, when cfg.RefreshOnStartup is set, it runs an immediate fetch THEN a
// check — in that order, not concurrently. Without ordering, the check kicks off
// against whatever proxies are already persisted (possibly stale from a prior
// run) while the fetch is still saving the freshly-fetched set, so the check
// probes the wrong (stale) nodes and finishes suspiciously fast. Sequencing
// guarantees the check runs against the just-fetched set.
func (s *Scheduler) Start(ctx context.Context) error {
	s.rootCtxMu.Lock()
	s.rootCtx = ctx
	s.rootCtxMu.Unlock()
	// Snapshot the initial config under s.mu so the tickers Start builds match
	// the value the loops will read via currentInterval on their first
	// change-check. A concurrent UpdateConfig at boot is not expected, but
	// reading under the lock keeps Start race-free under -race.
	s.mu.Lock()
	fetchInterval := s.cfg.FetchInterval
	checkInterval := s.cfg.CheckInterval
	reaperInterval := s.cfg.ReaperInterval
	refreshOnStartup := s.cfg.RefreshOnStartup
	s.mu.Unlock()
	fetchTick := s.clock.NewTicker(fetchInterval)
	defer fetchTick.Stop()
	checkTick := s.clock.NewTicker(checkInterval)
	defer checkTick.Stop()

	// reaperTick drives reaperLoop. Only allocate when a reaper interval is
	// configured; a zero ReaperInterval disables the reaper entirely (tests).
	var reaperTick Ticker
	if reaperInterval > 0 {
		reaperTick = s.clock.NewTicker(reaperInterval)
		defer reaperTick.Stop()
	}

	// Startup kick. Two modes:
	//  - RefreshOnStartup: fetch first, THEN check — sequenced so the check
	//    probes the freshly-fetched nodes rather than stale persisted state.
	//    Without ordering, the check kicks off against whatever proxies are
	//    already persisted while the fetch is still saving the freshly-fetched
	//    set, so the check probes the wrong (stale) nodes and finishes
	//    suspiciously fast. This is the production default.
	//  - !RefreshOnStartup (tests): both kick immediately + concurrently, so the
	//    loops are testable without waiting for a fetch.
	if refreshOnStartup {
		go func() {
			_ = s.runFetch(ctx)
			if ps, err := s.store.List(ctx, allFilter()); err == nil && len(ps) > 0 {
				_ = s.runCheck(ctx)
			}
		}()
	} else {
		go func() { _ = s.runFetch(ctx) }()
		go func() { _ = s.runCheck(ctx) }()
	}

	var wg sync.WaitGroup
	if reaperTick != nil {
		wg.Add(1)
		go func() { defer wg.Done(); s.reaperLoop(ctx, reaperTick) }()
	}
	wg.Add(2)
	go func() { defer wg.Done(); s.fetchLoop(ctx, fetchTick) }()
	go func() { defer wg.Done(); s.checkLoop(ctx, checkTick) }()
	wg.Wait()
	s.jobWg.Wait()
	return ctx.Err()
}

// fetchLoop fires a fetch on every tick until ctx is cancelled. It detects a
// FetchInterval change (hot-reload via UpdateConfig) on each tick: when the
// current interval differs from the one the ticker was built with, it Stop()s
// the old ticker and replaces it with one at the new interval, so a settings
// change takes effect within one tick instead of waiting for a restart.
func (s *Scheduler) fetchLoop(ctx context.Context, tk Ticker) {
	cur := s.currentInterval(intervalFetch)
	for {
		select {
		case <-ctx.Done():
			tk.Stop()
			return
		case <-tk.C():
			_ = s.runFetch(ctx)
			if next := s.currentInterval(intervalFetch); next != cur && next > 0 {
				tk.Stop()
				tk = s.clock.NewTicker(next)
				cur = next
			}
		}
	}
}

// checkLoop fires a check on every tick until ctx is cancelled. It hot-swaps
// its ticker the same way fetchLoop does when CheckInterval changes.
func (s *Scheduler) checkLoop(ctx context.Context, tk Ticker) {
	cur := s.currentInterval(intervalCheck)
	for {
		select {
		case <-ctx.Done():
			tk.Stop()
			return
		case <-tk.C():
			_ = s.runCheck(ctx)
			if next := s.currentInterval(intervalCheck); next != cur && next > 0 {
				tk.Stop()
				tk = s.clock.NewTicker(next)
				cur = next
			}
		}
	}
}

// reaperLoop periodically drops nodes whose ExpiresAt is in the past. It is
// the age-based complement to the streak-based auto blacklist: a node that
// simply stops being re-advertised by its source (so saveFetched never
// refreshes its ExpiresAt) ages out here instead of lingering as a dead record
// forever. Manual nodes never get an ExpiresAt, so they are immune. A
// nil/zero-interval ticker means Start never launched this loop.
//
// When s.leaseLookup is nil, the loop delegates to store.DeleteStale — the
// original blunt expiry sweep — so callers that do not wire a lease lookup see
// zero behavior change. When s.leaseLookup is set (sticky enabled), the loop
// instead walks the store via List and reaps expired non-manual nodes one by
// one, but skips any node whose EgressIP still serves one or more active
// sticky leases (leaseLookup reports > 0). This keeps a pinned node alive for
// the remainder of its in-flight sticky session even after its source TTL has
// lapsed, instead of yanking the egress IP out from under a live client. The
// per-node expiry test mirrors store.DeleteStale exactly (manual → skip,
// ExpiresAt.IsZero → skip, !ExpiresAt.Before(now) → skip) so the only
// behavioral delta is the lease-pinned retention. A node whose EgressIP was
// never captured ("") reports lease count 0 and is reaped normally.
//
// Hot-reload: a ReaperInterval change is detected on each tick. Setting the
// interval to 0 (disable the reaper) makes the loop exit; a positive change
// swaps in a fresh ticker at the new interval.
func (s *Scheduler) reaperLoop(ctx context.Context, tk Ticker) {
	cur := s.currentInterval(intervalReaper)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C():
			removed, err := s.reapExpired(ctx)
			if err != nil {
				s.logger.Errorf("reaper: delete stale failed: %v", err)
				s.publishLog("error", "reaper: delete stale failed: "+err.Error())
			} else if removed > 0 {
				s.logger.Infof("reaper: removed %d expired nodes", removed)
				s.publishLog("info", fmt.Sprintf("reaper: removed %d expired nodes", removed))
			}
			// Re-read the configured reaper interval. A change to 0 disables
			// the reaper: exit the loop (the goroutine returns and its ticker
			// is never read again). A positive change swaps the ticker.
			next := s.currentInterval(intervalReaper)
			if next == 0 {
				tk.Stop()
				return
			}
			if next != cur {
				tk.Stop()
				tk = s.clock.NewTicker(next)
				cur = next
			}
		}
	}
}

// reapExpired runs one expiry sweep. When leaseLookup is unset it is a thin
// wrapper over store.DeleteStale (the original blunt sweep) so unwired callers
// see no behavior change. When leaseLookup is set, it walks the store via List
// and applies the same expiry predicate as store.DeleteStale (manual → skip,
// ExpiresAt.IsZero → skip, !ExpiresAt.Before(now) → skip), but additionally
// retains an expired non-manual node whose EgressIP still serves one or more
// active sticky leases — those are left in place and not counted as removed.
// The retained set ages out naturally on a later tick once its leases drain.
// A List or Delete error aborts the sweep and surfaces to the loop's logger;
// the loop tolerates a store that cannot List by falling back to DeleteStale.
func (s *Scheduler) reapExpired(ctx context.Context) (int, error) {
	if s.leaseLookup == nil {
		return s.store.DeleteStale(ctx, s.clock.Now())
	}
	now := s.clock.Now()
	nodes, err := s.store.List(ctx, allFilter())
	if err != nil {
		// Fall back to the blunt sweep so a store that cannot List still
		// reaps expired nodes (the lease-pinned retention is a refinement,
		// not a correctness gate).
		return s.store.DeleteStale(ctx, now)
	}
	removed := 0
	for _, p := range nodes {
		// Mirror store.DeleteStale's expiry predicate exactly so the only
		// behavioral delta vs the blunt sweep is the lease-pinned retention.
		if p.Source == "manual" {
			continue
		}
		if p.ExpiresAt.IsZero() {
			continue
		}
		if !p.ExpiresAt.Before(now) {
			continue
		}
		// Expired and non-manual: keep it only if a live sticky lease is
		// still pinned to its egress IP. An empty EgressIP (never captured)
		// reports lease count 0 and is reaped normally.
		if s.leaseLookup(p.EgressIP) > 0 {
			continue
		}
		if err := s.store.Delete(ctx, p.ID); err != nil {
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
	if s.fetcher == nil {
		return errors.New("no fetcher")
	}
	fetchStart := s.clock.Now()
	raws, err := s.fetcher.FetchAll(ctx)
	if err != nil {
		s.publish(Event{Type: "fetch.error", Err: err.Error()})
		s.logger.Errorf("fetch: FetchAll failed: %v", err)
		s.publishLog("error", "fetch failed: "+err.Error())
		// Record the fetch duration even on failure so /metrics shows the
		// wall-clock cost of a failed fetch (the source label is "_aggregate"
		// because runFetch fetches all sources at once).
		if pm, ok := s.metrics.(promSchedulerMetrics); ok {
			pm.RecordFetchResult("_aggregate", s.clock.Now().Sub(fetchStart), err)
		}
		return err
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
	return nil
}

// TriggerCheck starts a check run. If a run is already active it returns the
// in-flight job id and ErrAlreadyRunning. The returned job id uniquely labels
// the run for progress events. The provided ctx is ignored in favor of the
// scheduler's own long-lived context (see TriggerFetch for why).
func (s *Scheduler) TriggerCheck(_ context.Context) (string, error) {
	jobID := newJobID()
	s.mu.Lock()
	if s.activeJob != "" {
		id := s.activeJob
		s.mu.Unlock()
		return id, ErrAlreadyRunning
	}
	s.activeJob = jobID
	s.mu.Unlock()

	// Run in the background under the long-lived context. Progress is published
	// as batches complete (see runCheckWithJob), so the caller never blocks —
	// and the probes outlive the originating HTTP request.
	s.jobWg.Add(1)
	go func() {
		defer s.jobWg.Done()
		s.runCheckWithJob(s.backgroundCtx(), jobID)
	}()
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
// publishes progress + done events. When the checker supports streaming
// (CheckWithProgress), results are persisted and progress is published in
// batches as they complete, so healthy nodes surface during the run and the
// dashboard's progress bar advances in real time instead of jumping from 0%
// to 100% at the end.
func (s *Scheduler) runCheckWithJob(ctx context.Context, jobID string) error {
	defer func() {
		s.mu.Lock()
		if s.activeJob == jobID {
			s.activeJob = ""
		}
		s.mu.Unlock()
	}()

	checkStart := s.clock.Now()
	ps, err := s.store.List(ctx, allFilter())
	if err != nil {
		s.publish(Event{JobID: jobID, Type: "check.done", Err: err.Error()})
		s.logger.Errorf("check: list proxies failed: %v", err)
		s.publishLog("error", "check failed to list proxies: "+err.Error())
		return err
	}
	total := len(ps)
	s.resetProgress(total)
	s.publish(Event{JobID: jobID, Type: "check.progress", Total: total, Done: 0, Alive: 0})

	now := s.clock.Now()
	// finish derives the new lifecycle status from the just-checked Alive flag,
	// stamps LastCheck and bumps the success/failure counters. It also publishes
	// a node lifecycle event when the status actually flips (e.g. healthy ->
	// unavailable, or unavailable -> healthy/recovered) so the WS "node.event"
	// channel and /api/events surface state transitions to the operator. The
	// first-ever check (old status empty) is intentionally NOT published — there
	// is nothing to transition from.
	finish := func(p *model.Proxy) {
		oldStatus := string(p.Status)
		p.Status = deriveStatus(*p)
		p.LastCheck = now
		if p.Alive {
			p.LastSuccessAt = now
			p.SuccessCount++
		} else {
			p.LastFailureAt = now
			p.FailureCount++
		}
		newStatus := string(p.Status)
		if newStatus != oldStatus && oldStatus != "" {
			msg := "node " + p.ID + " status " + oldStatus + " -> " + newStatus
			s.publishNodeEvent(p, newStatus, msg)
		}
	}

	var alive int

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
				if batch[i].Alive {
					alive++
				}
			}
			if err := s.store.BulkSave(ctx, batch); err != nil {
				// Remember the first failure so the terminal check.done
				// carries it; abort further batch processing by returning the
				// error to CheckWithProgress.
				if streamErr == nil {
					streamErr = err
				}
				return err
			}
			s.addProgress(len(batch), alive)
			s.publish(Event{
				JobID: jobID,
				Type:  "check.progress",
				Total: total,
				Done:  s.progressDone(),
				Alive: alive,
			})
			return nil
		}
		_ = pc.CheckWithProgress(ctx, ps, progress, batchSize)
		if streamErr != nil {
			s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Alive: alive, Done: s.progressDone(), Err: streamErr.Error()})
			s.logger.Errorf("check: batch persist failed: %v", streamErr)
			s.publishLog("error", "check persist failed: "+streamErr.Error())
		} else {
			s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Alive: alive, Done: s.progressDone()})
		}
		if pm, ok := s.metrics.(promSchedulerMetrics); ok {
			pm.RecordCheckResult(s.clock.Now().Sub(checkStart), alive, total)
		}
		if s.afterCheck != nil {
			s.afterCheck(jobID, alive)
		}
		return streamErr
	}

	// Fallback: non-streaming checker (tests). Check all, then persist once.
	checked := s.checker.Check(ctx, ps)
	for i := range checked {
		finish(&checked[i])
		if checked[i].Alive {
			alive++
		}
	}
	if err := s.store.BulkSave(ctx, checked); err != nil {
		s.publish(Event{JobID: jobID, Type: "check.done", Err: err.Error()})
		s.logger.Errorf("check: persist failed: %v", err)
		s.publishLog("error", "check persist failed: "+err.Error())
		return err
	}
	s.setProgress(total, alive)
	s.publish(Event{JobID: jobID, Type: "check.progress", Total: total, Done: total, Alive: alive})
	s.publish(Event{JobID: jobID, Type: "check.done", Total: total, Alive: alive})
	if pm, ok := s.metrics.(promSchedulerMetrics); ok {
		pm.RecordCheckResult(s.clock.Now().Sub(checkStart), alive, total)
	}
	if s.afterCheck != nil {
		s.afterCheck(jobID, alive)
	}
	return nil
}

// resetProgress zeroes the in-flight counters and records the total.
func (s *Scheduler) resetProgress(total int) {
	s.progMu.Lock()
	s.progDone = 0
	s.progTotal = total
	s.progAlive = 0
	s.progUnhealthy = 0
	s.progMu.Unlock()
}

// addProgress records the completion of n more nodes with the running alive
// total, publishing the unhealthy count as the complement.
func (s *Scheduler) addProgress(n, alive int) {
	s.progMu.Lock()
	s.progDone += n
	s.progAlive = alive
	s.progUnhealthy = s.progDone - alive
	s.progMu.Unlock()
}

// setProgress sets the final totals.
func (s *Scheduler) setProgress(done, alive int) {
	s.progMu.Lock()
	s.progDone = done
	s.progAlive = alive
	s.progUnhealthy = done - alive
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

// deriveStatus returns the lifecycle status for a freshly-checked node.
// A blacklisted node whose probe now succeeds is auto-recovered: the marker
// is cleared (Status set to "") so StatusFromChecks re-derives it as healthy
// on the alive path below. A blacklisted node that is still dead keeps its
// marker (sticky until a probe or forward succeeds). Disabled is preserved
// unconditionally — an operator's explicit disable must not auto-recover.
func deriveStatus(p model.Proxy) model.NodeStatus {
	switch p.Status {
	case model.StatusDisabled:
		return p.Status
	case model.StatusBlacklisted:
		if p.Alive {
			// Probe recovered: drop the marker so the alive path re-derives
			// healthy (or "" for the caller to re-derive). Returning "" here
			// would skip the alive/dead re-derivation below, so instead fall
			// through by clearing the field and continuing.
			p.Status = ""
		} else {
			return model.StatusBlacklisted
		}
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
	jobID := newJobID()
	var src store.Source
	if s.sourceStore != nil {
		got, err := s.sourceStore.GetSource(ctx, id)
		if err != nil {
			return jobID, err
		}
		src = got
	}
	fetchStart := s.clock.Now()
	raws, err := s.sourceMgr.FetchSource(ctx, id)
	fetchDur := s.clock.Now().Sub(fetchStart)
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
	if pm, ok := s.metrics.(promSchedulerMetrics); ok {
		pm.RecordFetchResult(src.Name, fetchDur, err)
	}
	if err != nil {
		s.publish(Event{JobID: jobID, Type: "fetch.error", Err: err.Error(), Source: src.Name})
		s.logger.Errorf("refresh source %s: fetch failed: %v", src.Name, err)
		s.publishLog("error", "source "+src.Name+" fetch failed: "+err.Error())
		return jobID, err
	}
	ps := make([]model.Proxy, 0, len(raws))
	for _, rp := range raws {
		ps = append(ps, s.rawToProxy(rp, src.Name))
	}
	ps = dedupByHostPort(ps)
	if len(ps) > 0 {
		if err := s.saveFetched(ctx, ps); err != nil {
			s.publish(Event{JobID: jobID, Type: "fetch.error", Err: err.Error(), Source: src.Name})
			s.logger.Errorf("refresh source %s: save failed: %v", src.Name, err)
			s.publishLog("error", "source "+src.Name+" save failed: "+err.Error())
			return jobID, err
		}
	}
	s.publish(Event{JobID: jobID, Type: "fetch.done", Total: len(ps), Source: src.Name})
	return jobID, nil
}

// RefreshAll refreshes every source in the source store, returning a single
// job id that aggregates the run. The run is asynchronous: the call returns
// immediately with the job id so the HTTP handler can respond and the UI's
// "refresh all" button gives instant feedback. Sources are refreshed in a
// bounded-concurrency worker pool rather than sequentially, so a slow source
// can't stall the whole run. The provided ctx is ignored in favor of the
// scheduler's long-lived context (see TriggerFetch).
func (s *Scheduler) RefreshAll(_ context.Context) (string, error) {
	if s.sourceStore == nil {
		return "", errors.New("no source store")
	}
	jobID := newJobID()
	srcs, err := s.sourceStore.ListSources(s.backgroundCtx())
	if err != nil {
		return jobID, err
	}
	go s.runRefreshAll(jobID, srcs)
	return jobID, nil
}

// runRefreshAll refreshes the enabled sources concurrently under the scheduler's
// background context. Each per-source refresh publishes its own fetch.done /
// fetch.error event; this goroutine emits a final aggregate fetch.done when all
// complete.
func (s *Scheduler) runRefreshAll(jobID string, srcs []store.Source) {
	ctx := s.backgroundCtx()
	var enabled []store.Source
	for _, src := range srcs {
		if src.Enabled {
			enabled = append(enabled, src)
		}
	}
	const concurrency = 6
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	// total counts the sources we actually attempt (enabled ones); the UI uses
	// it to render "x of N sources refreshed" progress per-card.
	total := len(enabled)
	s.publish(Event{JobID: jobID, Type: "fetch.start", Total: total})
	for _, src := range enabled {
		// Per-source "fetch.start" so each card can flip to its refreshing state
		// immediately, mirroring the single-source refresh button.
		s.publish(Event{JobID: jobID, Type: "fetch.start", Source: src.Name})
		wg.Add(1)
		go func(src store.Source) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			_, _ = s.RefreshSource(ctx, src.ID)
		}(src)
	}
	wg.Wait()
	s.publish(Event{JobID: jobID, Type: "fetch.done", Total: total})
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
	_ Checker         = (*checker.Checker)(nil)
	_ progressChecker = (*checker.Checker)(nil)
)
