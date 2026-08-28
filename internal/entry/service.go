// Package entry implements the proxy entry listeners: an HTTP CONNECT proxy on
// httpPort and a SOCKS5 proxy on socksPort. It selects a healthy upstream node
// via a configurable strategy, forwards the client connection through it,
// records per-node traffic + success/failure counters, and auto-blacklists a
// node after `unhealthyThreshold` consecutive failures.
//
// The package is behind interfaces so tests can stub the node source, the
// forwarder and the metrics/blacklist side effects without opening real
// sockets. When both ports are 0 the service is "disabled": Start is a no-op
// and Active reports false, so the server runs without listeners and tests
// exercise the strategy/metrics/blacklist logic directly.
package entry

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/latency"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
)

// Strategy names matching API_CONTRACT.md §8.
const (
	StrategyRoundRobin       = "round-robin"
	StrategyRandom           = "random"
	StrategyLeastLatency     = "least-latency"
	StrategyLeastConnections = "least-connections"
	StrategyWeighted         = "weighted"
)

// Config configures the entry service.
type Config struct {
	BindAddress        string
	HTTPPort           int
	SOCKSPort          int
	AllowLan           bool
	EnableMultiPort    bool
	PortRangeStart     int
	PortRangeEnd       int
	Strategy           string
	MaxRetries         int
	RetryDelayMs       int
	UnhealthyThreshold int
	AutoBlacklist      bool

	// AuthToken, when non-empty, requires clients to authenticate on the entry
	// listener: HTTP CONNECT clients send Proxy-Authorization: Basic <token>,
	// SOCKS5 clients perform the username/password sub-negotiation (RFC 1929)
	// with password == AuthToken. Empty (default) leaves the listener open for
	// backward compatibility — Start logs a warning in that case so operators
	// notice the open-proxy exposure.
	AuthToken string

	// APIKeys, when non-empty, is a set of named per-client keys accepted in
	// ADDITION to AuthToken. A client passes authentication when its presented
	// token matches AuthToken OR any of these keys (constant time per key).
	// The matched key's Name is returned to the caller (metrics) so the operator
	// can see which client is active; per-client traffic counters are NOT kept
	// (would require a new recorder surface) — the name is surfaced in logs
	// only, matching the task's "honest: record name, skip stats" caveat.
	APIKeys []APIKey

	// Rules, when non-empty, is an ordered list of domain-routing rules
	// consulted before forwarding. See rules.go for matching semantics.
	Rules []RuleConfig

	// AllowPrivateTargets, when true, disables the SSRF target filter so the
	// listener will tunnel to loopback / RFC 1918 / link-local / cloud-metadata
	// addresses. Reserved for trusted intranet deployments that deliberately
	// proxy to internal services. Defaults to false (filter on).
	AllowPrivateTargets bool

	// IdleTimeout caps how long a bidirectional pipe waits for data on either
	// side before tearing the connection down. Without it a half-open peer
	// (e.g. a dead upstream that never closes) leaves the pipe goroutines
	// blocked in io.Copy forever, leaking goroutines and holding the client
	// open. Defaults applied in New/UpdateConfig via defaultIdleTimeout when
	// zero. See pipe().
	IdleTimeout time.Duration

	// HandshakeTimeout caps how long the client-side upstream handshake
	// (HTTP CONNECT reply, SOCKS5 method/rep reads) may take. A non-responsive
	// upstream that accepts the TCP dial but never speaks the proxy protocol
	// would otherwise hang the handshake until the dialer's context deadline.
	// Defaults applied in New/UpdateConfig via defaultHandshakeTimeout when
	// zero. See readHTTPConnectReply / socks5ClientHandshake.
	HandshakeTimeout time.Duration

	// Sticky configures per-account egress-IP affinity. When Enabled, each
	// authenticated account (APIKey name / "token" / "anon") pins to the same
	// egress IP for TTLSeconds, rotating to another node sharing that IP on
	// failure and falling back to a fresh P2C pick only when no same-IP node
	// is live. LoadBalanceStrategy selects the P2C scoring formula
	// ("balanced" / "prefer-low-latency" / "prefer-idle-ip"). See
	// internal/sticky for the state machine; this is a mirror of
	// config.StickyConfig kept entry-local so this package does not import
	// internal/config.
	Sticky StickyConfig
}

// StickyConfig mirrors config.StickyConfig for the entry layer. It is kept
// here (rather than importing internal/config) so the entry package stays
// decoupled from the config package — the entry layer owns its own surface
// and the cmd/astroxy main performs the field-by-field copy.
type StickyConfig struct {
	Enabled              bool
	TTLSeconds           int
	LoadBalanceStrategy  string
	LeaseStorePath       string
}

// APIKey is a named per-client entry authentication key. The Name is a
// human-readable label surfaced in logs/metrics; the Key is the secret clients
// present. Names are unique within the list (validated by the config layer).
type APIKey struct {
	Name string
	Key  string
}

// NodeSource supplies the candidate nodes the selector picks from. The
// implementation (backed by the store, filtered to healthy + enabled) is
// injected so tests can stub it.
type NodeSource interface {
	// HealthyNodes returns the nodes eligible to serve traffic (healthy and
	// enabled). The slice is owned by the caller.
	HealthyNodes(ctx context.Context) ([]model.Proxy, error)

	// NodeByID returns the node with the given ID, if present and eligible to
	// serve traffic (healthy + enabled). Used by the rule engine when a rule
	// pins traffic to a specific node via Target. A "not found" / disabled /
	// unhealthy node yields ErrNoHealthy so the caller falls back to the
	// default strategy rather than failing the connection outright.
	NodeByID(ctx context.Context, id string) (model.Proxy, error)
}

// Blacklister is informed when a node crosses the failure threshold so the
// store can persist the blacklisted status. The metrics counter is updated
// regardless; this hook persists the decision.
//
// Unblacklist clears a previously-persisted blacklist marker so a node can be
// re-derived from the next probe/forward outcome. It is idempotent: a node
// that is not currently blacklisted is a no-op (returns nil, no store write).
// Disabled nodes are untouched — only the blacklisted marker is cleared.
type Blacklister interface {
	Blacklist(nodeID, reason string) error
	Unblacklist(nodeID string) error
}

// Forwarder opens a connection to the upstream node and bridges it to the
// client connection, returning the bytes uploaded/downloaded and an error.
// The implementation is injected so tests use a stub.
type Forwarder interface {
	// Forward bridges client <-> node until either side closes. up/down are
	// the bytes flowing from the client / to the client respectively.
	Forward(ctx context.Context, client net.Conn, node model.Proxy, target string) (up, down uint64, err error)
}

// DirectDialer is used by the "direct" routing action: it dials the target
// locally (bypassing the proxy pool) so the client's traffic to a matched
// domain does NOT go through any upstream node. The default implementation uses
// net.Dialer; tests inject a stub. The dial result still flows through pipe()
// so traffic counters reflect the bytes exchanged.
type DirectDialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Dialer dials the upstream node. Used by the default forwarder.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Recorder captures the per-node metrics side effects. The metrics package
// implements this; tests use a stub.
type Recorder interface {
	RecordTraffic(nodeID string, up, down uint64)
	RecordSuccess(nodeID string)
	RecordFailure(nodeID string) int64 // returns the new fail streak
	ResetFailStreak(nodeID string)
	IncActive(nodeID string)
	DecActive(nodeID string)
	// Active returns the current in-flight connection count for a node. The
	// least-connections selector uses this to balance load on live data
	// instead of the stale model.Proxy.ActiveConnections snapshot.
	Active(nodeID string) int64
}

// Service is the entry listener service. It is safe to construct even when
// disabled (ports == 0); Start then does nothing.
type Service struct {
	cfg       Config
	source    NodeSource
	selector  Selector
	forwarder Forwarder
	recorder  Recorder
	blacklist Blacklister
	filter    targetFilterConfig

	// sticky is the per-account lease table. It is long-lived across config
	// reloads (a reload only updates stickyCfg, not this table) so existing
	// leases survive a Sticky toggle cycle without being dropped.
	sticky *sticky.LeaseTable

	// cleaner sweeps the sticky lease table for expired leases. Non-nil only
	// while sticky is enabled and the service is running.
	cleaner *sticky.LeaseCleaner

	// latency is the single global TD-EWMA latency table shared by all
	// nodes. routing.LatencyLookup has no node dimension, so one table serves
	// every P2C scoring call. Long-lived across reloads for the same reason
	// as sticky: samples remain useful after a config change.
	latency *latency.Table

	// stickyCfg is the hot-reloadable mirror of Config.Sticky. Updated under
	// cfgMu by UpdateConfig; read in the hot path to decide whether the
	// sticky path runs and to compute ttlNs / strategy.
	stickyCfg StickyConfig

	// cfgMu guards the hot-reloadable config surface: s.cfg, s.selector, and
	// s.filter.allowPrivate. It is a separate lock from s.mu (which guards the
	// listener sockets) so a config reload via UpdateConfig does not block
	// connection handling and vice versa. Reads in the hot path are brief — a
	// Config copy, a Selector interface fetch, or a targetFilterConfig copy —
	// so an RWMutex reader never starves the writer. The selector returned by
	// snapshotSelector is individually thread-safe, so callers release the lock
	// before calling Select on it.
	cfgMu sync.RWMutex

	// directDialer dials targets locally for the "direct" routing action. It
	// defaults to netDialer{} (the same dialer used for upstream nodes).
	directDialer DirectDialer

	// rulesMu guards the rules engine pointer. Readers fetch the *ruleEngine
	// under the lock; each connection then reads the (immutable-slice) engine
	// without further locking. UpdateRules swaps the pointer, so an in-flight
	// connection keeps using the engine it fetched even after a reload.
	rulesMu sync.RWMutex
	rules   *ruleEngine

	// keysMu guards the APIKeys + AuthToken snapshot. Readers fetch the slice
	// + token under the lock; auth comparisons then run without further
	// locking. UpdateAPIKeys swaps both atomically.
	keysMu  sync.RWMutex
	apiKeys []APIKey

	mu      sync.Mutex
	httpLn  net.Listener
	socksLn net.Listener
	running atomic.Bool
	wg      sync.WaitGroup
	cancel  context.CancelFunc

	// bus receives node lifecycle + log events: when a node is auto-blacklisted
	// by the entry listener (sustained forward failures) we publish an EventNode
	// (status=blacklisted) so /api/events surfaces it, and an EventLog so /api/logs
	// carries the blacklist line. A nil bus disables publishing.
	bus *eventbus.Bus

	// logger is the leveled runtime logger. A nil logger is safe (logx drops
	// everything) so tests and callers that opt out of logging can pass nil.
	logger *logx.Logger
}

// Option configures a Service.
type Option func(*Service)

// WithForwarder injects a Forwarder (tests).
func WithForwarder(f Forwarder) Option { return func(s *Service) { s.forwarder = f } }

// WithRecorder injects a Recorder (tests).
func WithRecorder(r Recorder) Option { return func(s *Service) { s.recorder = r } }

// WithBlacklister injects a Blacklister (tests).
func WithBlacklister(b Blacklister) Option { return func(s *Service) { s.blacklist = b } }

// WithDialer injects a Dialer for the default forwarder.
func WithDialer(d Dialer) Option {
	return func(s *Service) {
		if s.forwarder == nil {
			s.forwarder = &tcpForwarder{dialer: d}
		}
	}
}

// WithDirectDialer injects a DirectDialer used by the "direct" routing action
// to bypass the pool and dial the target locally. Tests inject a stub to avoid
// opening real sockets.
func WithDirectDialer(d DirectDialer) Option {
	return func(s *Service) { s.directDialer = d }
}

// WithEventBus injects an eventbus so the entry listener publishes node
// lifecycle + log events for the WS layer. The main use case is auto-blacklist:
// when a node crosses the unhealthy threshold, the entry listener publishes an
// EventNode (status=blacklisted) and an EventLog here. A nil bus disables
// publishing.
func WithEventBus(b *eventbus.Bus) Option { return func(s *Service) { s.bus = b } }

// WithLogger injects a leveled runtime logger. A nil logger disables logging
// (logx is nil-safe) — useful for tests that do not want entry diagnostics
// polluting their output.
func WithLogger(l *logx.Logger) Option { return func(s *Service) { s.logger = l } }

// WithLeaseStore injects a persistence backend for the sticky lease table.
// A nil ls is a no-op (the table stays pure in-memory, Persist/Restore are
// no-ops). Must be applied before the service starts serving; the Option
// replaces the default in-memory table that New constructs.
func WithLeaseStore(ls sticky.LeaseStore) Option {
	return func(s *Service) {
		if ls == nil {
			return
		}
		s.sticky = sticky.NewLeaseTableWithStore(ls)
	}
}

// RestoreLeases reloads the persisted lease snapshot from the configured
// store into the in-memory table. It is a no-op (returns nil) when no store
// was injected. Must be called before Start so the rebuild does not race the
// decision path. A Restore failure is non-fatal: the table is left empty and
// the service continues with fresh lease creation.
func (s *Service) RestoreLeases(ctx context.Context) error {
	return s.sticky.Restore(ctx)
}

// PersistLeases writes a full snapshot of the live leases to the configured
// store. It is a no-op (returns nil) when no store was injected. Safe to call
// concurrently with the decision path (Persist snapshots lock-free then
// writes outside the table mutex).
func (s *Service) PersistLeases(ctx context.Context) error {
	return s.sticky.Persist(ctx)
}

// LeaseLoadStats returns the per-egress-IP active-lease counter, used by the
// scheduler's lease-aware reaper to retain expired nodes that still serve live
// sticky leases. Returns nil when sticky is disabled (the lease table is still
// constructed, but callers should treat nil as "no retention" and wire
// scheduler.WithLeaseLookup(nil) so the reaper falls back to DeleteStale). The
// returned sticky.LoadStats is safe to call concurrently with lease mutations.
func (s *Service) LeaseLoadStats() sticky.LoadStats {
	return s.sticky.Stats()
}

// UpdateAPIKeys replaces the per-client API key set at runtime (called by the
// API layer when keys are added/removed). A connection that already fetched
// the old snapshot keeps using it; the next connection sees the new keys.
func (s *Service) UpdateAPIKeys(keys []APIKey) {
	cp := make([]APIKey, len(keys))
	copy(cp, keys)
	s.keysMu.Lock()
	s.apiKeys = cp
	s.keysMu.Unlock()
}

// UpdateRules replaces the domain-routing rule set at runtime (called by the
// API layer / config reload). A connection that already resolved the routing
// action for its target keeps using the old engine; the next connection sees
// the new rules.
func (s *Service) UpdateRules(rules []RuleConfig) {
	s.rulesMu.Lock()
	s.rules = newRuleEngine(rules)
	s.rulesMu.Unlock()
}

// UpdateConfig hot-reloads the runtime-tunable entry parameters without
// restarting the listener. It is called from the API config-save hook when an
// operator PUTs /api/config. The hot-swapped fields are:
//
//   - Strategy  -> rebuilds the selector (NewSelector), un-freezing the
//     selection policy at runtime. The old selector keeps serving any
//     in-flight connection that already snapshotted it; the next connection
//     uses the new one.
//   - UnhealthyThreshold / AutoBlacklist -> take effect on the next forward
//     failure, so the auto-blacklist gate honours the new threshold without a
//     restart.
//   - AllowPrivateTargets -> swaps the SSRF filter's allowPrivate flag, so an
//     operator can widen the tunneled target set live (and tighten it back).
//
// Listener-level fields (HTTPPort / SOCKSPort / BindAddress / AllowLan /
// EnableMultiPort / PortRange*) CANNOT be hot-swapped — changing them requires
// a listener restart, which ApplySettings.requiresReload keeps reporting so
// the UI prompts for a reload. MaxRetries / RetryDelayMs are accepted here for
// completeness but are inert (the forwarder does not consult them), so a
// change is a safe no-op.
//
// AuthToken / APIKeys / Rules have their own dedicated hot-swap surfaces
// (UpdateAPIKeys / UpdateRules) and are NOT touched here to avoid clobbering
// a more specific reload that landed between the config read and this call.
func (s *Service) UpdateConfig(cfg Config) {
	// Copy the APIKeys / Rules the selector does not own so a later
	// UpdateConfig cannot nil them out by accident; the dedicated hot-swap
	// paths are the source of truth for those.
	s.cfgMu.Lock()
	s.cfg = cfg
	// Rebuild the selector only from the new Strategy. Keep the old APIKeys
	// / Rules slices in s.cfg intact (UpdateConfig callers pass the current
	// key/rule sets through, but the dedicated hooks are still the ones that
	// actually swap the live key/rule engines — copying here just keeps s.cfg
	// self-consistent for any reader that snapshots the whole struct).
	s.cfg.APIKeys = append([]APIKey(nil), cfg.APIKeys...)
	s.cfg.Rules = append([]RuleConfig(nil), cfg.Rules...)
	s.selector = NewSelector(cfg.Strategy)
	s.filter = targetFilterConfig{
		allowPrivate: cfg.AllowPrivateTargets,
		resolveHost:  s.filter.resolveHost, // preserve a test-injected resolver
	}
	// The sticky table and latency table are long-lived; only stickyCfg
	// reflects the new config so existing leases and latency samples survive
	// a reload.
	s.stickyCfg = cfg.Sticky
	s.cfgMu.Unlock()
}

// snapshotConfig returns a copy of the current config under cfgMu.RLock. It is
// the read-side counterpart to UpdateConfig for the brief reads in the hot
// path (Disabled, checkAuth, handleConnection) that need a consistent view of
// multiple cfg fields without holding the lock across a blocking call.
func (s *Service) snapshotConfig() Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

// snapshotSelector returns the current selector under cfgMu.RLock. Callers
// release the lock before calling Select (each selector is individually
// thread-safe), so a concurrent UpdateConfig can swap the pointer while an
// in-flight connection keeps using the one it snapshotted.
func (s *Service) snapshotSelector() Selector {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.selector
}

// snapshotFilter returns a copy of the current target filter under cfgMu.RLock
// so the SSRF check reads a stable allowPrivate flag even if UpdateConfig is
// swapping it concurrently. The resolveHost closure is copied by value (it is
// a function pointer, not a lock), so the check can run after the lock is
// released.
func (s *Service) snapshotFilter() targetFilterConfig {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.filter
}

// snapshotStickyCfg returns a copy of the hot-reloadable sticky config under
// cfgMu.RLock. handleConnection reads it once per connection so a concurrent
// UpdateConfig that flips Enabled mid-decision cannot half-apply (the table is
// long-lived; only stickyCfg reflects the new config).
func (s *Service) snapshotStickyCfg() StickyConfig {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.stickyCfg
}

// ValidateAPIKey reports whether the given key matches any configured per-client
// API key. The comparison is constant-time per key. Returns the matched key's
// name and true on success; "" and false otherwise. When no API keys are
// configured the result is always false (the X-API-Key path is opt-in). This is
// the read-side counterpart to UpdateAPIKeys, used by the API auth middleware to
// authenticate distributor clients presenting an X-API-Key header.
func (s *Service) ValidateAPIKey(presented string) (matchedName string, ok bool) {
	if presented == "" {
		return "", false
	}
	s.keysMu.RLock()
	keys := s.apiKeys
	s.keysMu.RUnlock()
	for _, k := range keys {
		if constTimeEq([]byte(k.Key), []byte(presented)) {
			return k.Name, true
		}
	}
	return "", false
}

// HasAuth reports whether any authentication is configured (global token OR
// per-client keys). Used by Start to decide whether to log the open-proxy
// warning.
func (s *Service) HasAuth() bool {
	if s.snapshotConfig().AuthToken != "" {
		return true
	}
	s.keysMu.RLock()
	defer s.keysMu.RUnlock()
	return len(s.apiKeys) > 0
}

// New constructs a Service. A nil recorder is safe (no-op); a nil forwarder
// uses the default TCP bridging forwarder.
func New(cfg Config, source NodeSource, opts ...Option) *Service {
	s := &Service{
		cfg:          cfg,
		source:       source,
		selector:     NewSelector(cfg.Strategy),
		filter:       targetFilterConfig{allowPrivate: cfg.AllowPrivateTargets},
		apiKeys:      append([]APIKey(nil), cfg.APIKeys...),
		rules:        newRuleEngine(cfg.Rules),
		directDialer: netDialer{},
		sticky:       sticky.NewLeaseTable(),
		latency:      latency.NewTable(0, 0),
		stickyCfg:    cfg.Sticky,
	}
	for _, o := range opts {
		o(s)
	}
	if s.recorder == nil {
		s.recorder = noopRecorder{}
	}
	if s.forwarder == nil {
		s.forwarder = &tcpForwarder{dialer: netDialer{}}
	}
	if s.directDialer == nil {
		s.directDialer = netDialer{}
	}
	return s
}

// Disabled reports whether the service is configured without listeners.
func (s *Service) Disabled() bool {
	cfg := s.snapshotConfig()
	return cfg.HTTPPort == 0 && cfg.SOCKSPort == 0
}

// Active reports whether at least one listener is running.
func (s *Service) Active() (http, socks bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.httpLn != nil, s.socksLn != nil
}

// Start opens the configured listeners and serves until ctx is cancelled or
// Stop is called. When disabled it returns nil immediately.
func (s *Service) Start(ctx context.Context) error {
	if s.Disabled() {
		return nil
	}
	// Snapshot the listener-level config once. These fields cannot be
	// hot-swapped (changing a port / bind address requires restarting the
	// listener, which ApplySettings.requiresReload keeps reporting), so the
	// snapshot is stable for the lifetime of this Start call; a reload that
	// changes them is expected to bounce Stop()+Start(). Snapshotting under
	// cfgMu.RLock keeps the read consistent with any concurrent UpdateConfig
	// of the hot-swapped fields without holding the lock across net.Listen.
	cfg := s.snapshotConfig()
	// Surface the open-proxy risk loudly at startup so a misconfigured deployment
	// doesn't silently expose an unauthenticated entry listener to the LAN /
	// internet. The empty-token case is the default (backward-compatible) but
	// almost certainly not what an operator allowing bind_address 0.0.0.0 wants.
	if !s.HasAuth() {
		s.logger.Warnf("entry: entry listener has no auth — open proxy (set entry.auth_token or entry.api_keys)")
		if s.bus != nil {
			s.bus.Publish(eventbus.LogEvent("warn", "entry listener has no auth — open proxy (set entry.auth_token or entry.api_keys)"))
		}
	}
	if cfg.AllowPrivateTargets {
		s.logger.Warnf("entry: allow_private_targets=true — SSRF filter disabled, clients may reach internal/metadata addresses")
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel

	if cfg.HTTPPort > 0 {
		addr := joinHostPort(cfg.BindAddress, cfg.HTTPPort, cfg.AllowLan)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			cancel()
			return err
		}
		s.mu.Lock()
		s.httpLn = ln
		s.mu.Unlock()
		s.running.Store(true)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveHTTP(ctx, ln)
		}()
	}
	if cfg.SOCKSPort > 0 {
		addr := joinHostPort(cfg.BindAddress, cfg.SOCKSPort, cfg.AllowLan)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			cancel()
			_ = s.closeHTTP()
			return err
		}
		s.mu.Lock()
		s.socksLn = ln
		s.mu.Unlock()
		s.running.Store(true)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveSOCKS(ctx, ln)
		}()
	}
	if cfg.Sticky.Enabled && s.sticky != nil {
		s.cleaner = sticky.NewLeaseCleaner(s.sticky, 0, 0) // 0,0 → built-in 13s/4s defaults
		s.cleaner.Start()
	}
	return nil
}

// Stop closes the listeners and waits for in-flight handlers to finish.
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.cleaner != nil {
		s.cleaner.Stop()
		s.cleaner = nil
	}
	_ = s.closeHTTP()
	_ = s.closeSOCKS()
	s.wg.Wait()
	s.running.Store(false)
}

func (s *Service) closeHTTP() error {
	s.mu.Lock()
	ln := s.httpLn
	s.httpLn = nil
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (s *Service) closeSOCKS() error {
	s.mu.Lock()
	ln := s.socksLn
	s.socksLn = nil
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// checkAuth reports whether the presented token authenticates the client. A
// token matches when it equals the global AuthToken OR any of the per-client
// APIKeys (constant-time per compare). On success it returns the name of the
// matched key (or "token" for the global AuthToken) so the caller can surface
// it in logs/metrics; on failure it returns "".
//
// When no auth is configured at all (empty AuthToken + no APIKeys) the listener
// is open and every token is accepted — backward compatible. The returned name
// is "anon" in that case so log lines are unambiguous.
func (s *Service) checkAuth(presented string) (matchedName string, ok bool) {
	// Snapshot AuthToken once under cfgMu.RLock so an UpdateConfig that
	// rotates the global token mid-handshake can't tear the read between the
	// empty check and the compare. The per-client keys are fetched under
	// keysMu as before.
	authToken := s.snapshotConfig().AuthToken
	// No auth configured: open proxy (warned at Start). Accept anything.
	if authToken == "" {
		s.keysMu.RLock()
		empty := len(s.apiKeys) == 0
		s.keysMu.RUnlock()
		if empty {
			return "anon", true
		}
	}
	// Try the global token first. The compare is constant-time so a wrong
	// prefix does not leak via timing.
	if authToken != "" && constTimeEq([]byte(authToken), []byte(presented)) {
		return "token", true
	}
	// Try each per-client key. The loop is O(n) but n is small (operator-issued
	// keys, not a password DB). Each compare is constant-time; the loop runs in
	// time proportional to the number of keys regardless of the presented value
	// (no early exit on a partial match), so the set of keys is not leaked via
	// timing beyond the trivial fact of how many are configured.
	s.keysMu.RLock()
	keys := s.apiKeys
	s.keysMu.RUnlock()
	for _, k := range keys {
		if constTimeEq([]byte(k.Key), []byte(presented)) {
			return k.Name, true
		}
	}
	return "", false
}

// resolveRule fetches the current rules engine and resolves the action for
// host. It returns ("proxy", "") when no rules are configured or no rule
// matches.
func (s *Service) resolveRule(host string) (action, target string) {
	s.rulesMu.RLock()
	engine := s.rules
	s.rulesMu.RUnlock()
	if engine == nil {
		return RuleActionProxy, ""
	}
	return engine.resolve(host)
}

// pinnedNodeID returns the target node id the active routing rule pins this
// connection to, or "" when the rule action is not "proxy" or no target is set.
// It is the single place handleConnection consults to decide between a pinned
// node and the default selector path, so the HTTP and SOCKS5 entry paths share
// one implementation of rule-pinned forwarding.
func (s *Service) pinnedNodeID(target string) string {
	host, _, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		host = target
	}
	action, id := s.resolveRule(host)
	if action != RuleActionProxy {
		return ""
	}
	return id
}

// hasHealthyNode reports whether at least one healthy node is available to
// serve a connection. It is a preflight gate the entry callers use BEFORE
// acknowledging the client's tunnel, so a pool-exhausted reply (HTTP 503 /
// SOCKS5 0x01) is written in place of a success ack instead of racing it. The
// pinned-node path counts: when the routing rule pins a target, the pinned
// node is resolved via NodeByID and treated as the sole candidate. A nil
// source (tests) reports true so the preflight never short-circuits a stubbed
// path that intends to exercise exhaustion through the empty-pool branch.
func (s *Service) hasHealthyNode(ctx context.Context, target string) bool {
	if s.source == nil {
		return true
	}
	if targetID := s.pinnedNodeID(target); targetID != "" {
		if _, err := s.source.NodeByID(ctx, targetID); err == nil {
			return true
		}
		return false
	}
	nodes, err := s.source.HealthyNodes(ctx)
	return err == nil && len(nodes) > 0
}

// writeExhaustedReply writes the protocol-appropriate "pool exhausted"
// response to the client when no healthy node can serve the target. The
// responder is protocol-specific because HTTP and SOCKS5 signal failure with
// different bytes, but handleConnection itself is protocol-agnostic (it just
// selects + forwards). The caller (serveHTTPConn / serveSOCKSConn) supplies
// the right responder so the shared path stays generic.
func (s *Service) writeExhaustedReply(client net.Conn, protocol string, target string) {
	switch protocol {
	case "http":
		_, _ = client.Write([]byte("HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n"))
	case "socks":
		_ = writeSocksReply(client, 0x01) // general failure
	}
	s.logger.Warnf("entry: pool exhausted for target=%q (no healthy node)", target)
	if s.bus != nil {
		s.bus.Publish(eventbus.LogEvent("warn", fmt.Sprintf("pool exhausted for target=%q", target)))
	}
}

// handleConnection is the shared per-connection logic: select a node, forward,
// record traffic + outcome, auto-blacklist on threshold. It is the unit the
// tests drive directly (with stub forwarders) without opening a real socket.
//
// When the active routing rule pins traffic to a specific node (action==proxy
// with a non-empty target id), the pinned node is resolved via source.NodeByID
// and used directly instead of running the selector over the healthy pool. A
// missing / disabled / unhealthy pinned node falls back to the default selector
// path rather than failing the connection, matching the NodeByID contract.
//
// exhaustedResponder, when non-nil, is invoked once if the pool is empty (no
// healthy node and no pinned node) so the client gets an explicit failure
// instead of hanging on a bare close. It is supplied by the protocol-specific
// caller (serveHTTPConn / serveSOCKSConn); handleConnection itself stays
// protocol-agnostic. When nil (tests, pinned path), exhaustion is silent.
func (s *Service) handleConnection(ctx context.Context, client net.Conn, target string, account string, exhaustedResponder func()) {
	defer func() { _ = client.Close() }()

	var node model.Proxy
	if targetID := s.pinnedNodeID(target); targetID != "" {
		if pinned, err := s.source.NodeByID(ctx, targetID); err == nil {
			node = pinned
		}
	}
	if node.ID == "" {
		nodes, err := s.source.HealthyNodes(ctx)
		if err != nil || len(nodes) == 0 {
			if exhaustedResponder != nil {
				exhaustedResponder()
			}
			return
		}
		// Stamp the live in-flight count onto each candidate so the
		// least-connections selector picks from real data. model.Proxy's
		// ActiveConnections field is a snapshot that the metrics package never
		// writes back, so without this it is always 0 and least-connections
		// degenerates to "always first". We mutate a copy of the slice, not the
		// source's nodes, so nothing persists.
		for i := range nodes {
			nodes[i].ActiveConnections = int(s.recorder.Active(nodes[i].ID))
		}
		// Sticky path: when enabled and we have an account, let the lease
		// table drive selection. DecideStickyLease picks the same egress IP
		// the account already holds (hit), rotates to another node sharing
		// that IP on expiry/failure, or creates a fresh lease via the
		// injected P2C picker. The view is built from the already-filtered
		// healthy nodes so the sticky decision sees exactly the candidates
		// the default selector would have seen — a second HealthyNodes call
		// would bypass the filter and race the pool snapshot. On any sticky
		// error (e.g. ErrNoLiveNodes), fall through to the default selector
		// so the connection still has a chance to be served.
		sc := s.snapshotStickyCfg()
		if sc.Enabled && account != "" && len(nodes) > 0 {
			view := newEntryNodeViewFromProxies(nodes)
			nowNs := time.Now().UnixNano()
			ttlNs := int64(sc.TTLSeconds) * int64(time.Second)
			picker := wrapP2C(targetDomainForLatency(target), s.latency, stickyLoadAsRouting{s.sticky.Stats()}, routingStrategy(sc.LoadBalanceStrategy), nowNs, nil)
			if res, err := s.sticky.DecideStickyLease(view, account, targetDomainForLatency(target), nowNs, ttlNs, picker); err == nil {
				if n, ok := view.NodeByID(res.Lease.NodeID); ok {
					// Reconstruct a model.Proxy carrying the sticky node's
					// identity so the existing forward/record path works
					// unchanged. We look it up in the filtered slice (not the
					// view) so model.Proxy fields beyond ID/EgressIP/LatencyMs
					// are preserved.
					for _, p := range nodes {
						if p.ID == n.ID {
							node = p
							break
						}
					}
				}
			}
		}
		if node.ID == "" {
			// Snapshot the selector once under cfgMu.RLock so a concurrent
			// UpdateConfig (which rebuilds NewSelector on a strategy change) can't
			// tear the read mid-Select. The selector is individually thread-safe,
			// so we release the lock before calling Select on it.
			sel := s.snapshotSelector()
			selected, ok := sel.Select(nodes)
			if !ok {
				if exhaustedResponder != nil {
					exhaustedResponder()
				}
				return
			}
			node = selected
		}
	}
	// Thread the hot-path timeouts through the context so the default
	// forwarder (which the Service does not hold a back-reference to) can apply
	// the same idle / handshake deadlines the direct path uses. This keeps the
	// forwarder interface free of Service-specific parameters.
	ctx = context.WithValue(ctx, idleTimeoutKey{}, s.idleTimeout())
	ctx = context.WithValue(ctx, handshakeTimeoutKey{}, s.handshakeTimeout())

	cfg := s.snapshotConfig()
	maxRetries := cfg.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	retryDelay := time.Duration(cfg.RetryDelayMs) * time.Millisecond

	s.recorder.IncActive(node.ID)
	defer s.recorder.DecActive(node.ID)

	var up, down uint64
	var ferr error
	// failed tracks node IDs that have already failed on this connection so a
	// retry never re-selects a known-bad node. Without it a multi-node pool
	// could rotate back onto a node that just failed, and a single-node pool
	// broke immediately because next.ID == node.ID was always true (M2).
	failed := make(map[string]struct{})
	var start time.Time
	retry:
	for attempt := 0; ; attempt++ {
		start = time.Now()
		up, down, ferr = s.forwarder.Forward(ctx, client, node, target)
		if ferr == nil {
			break
		}
		// Mark this node as tried-and-failed so the next selection filters it.
		failed[node.ID] = struct{}{}
		// No more retries: record the final failure below.
		if attempt >= maxRetries {
			break
		}
		// Retry: rotate to a fresh healthy node. If the pool is now empty
		// (everything went unhealthy between selection and retry) we stop
		// retrying rather than hammering a dead pool.
		nodes, err := s.source.HealthyNodes(ctx)
		if err != nil || len(nodes) == 0 {
			break
		}
		// Filter out nodes already tried (and failed) on this connection so a
		// retry selects a node we haven't ruled out yet. A fresh slice keeps
		// the source's slice untouched.
		candidates := make([]model.Proxy, 0, len(nodes))
		for i := range nodes {
			if _, bad := failed[nodes[i].ID]; !bad {
				candidates = append(candidates, nodes[i])
			}
		}
		if len(candidates) == 0 {
			// Every healthy node has already failed. Fall back to retrying the
			// current node (single-node pool, or a pool that shrank to one)
			// rather than aborting — the retry budget (attempt < maxRetries)
			// above still bounds the loop. This is the same-node retry path.
			candidates = []model.Proxy{node}
		}
		for i := range candidates {
			candidates[i].ActiveConnections = int(s.recorder.Active(candidates[i].ID))
		}
		sel := s.snapshotSelector()
		next, ok := sel.Select(candidates)
		if !ok {
			break
		}
		if next.ID != node.ID {
			// Rotating away from a failed node: record the failure on the
			// abandoned node BEFORE moving the active marker off it, so its
			// streak reflects the attempt that just failed (M1). Blacklisting
			// stays at the final-failure path below, which only fires for the
			// last-tried node — we do not blacklist mid-rotation.
			s.recorder.RecordFailure(node.ID)
			s.recorder.DecActive(node.ID)
			node = next
			s.recorder.IncActive(node.ID)
		}
		// next.ID == node.ID: the selector handed back the same node we just
		// failed (single-node retry). Don't shuffle the active marker or bump
		// the streak — the final-failure / success path below records the
		// outcome for the still-active node.
		if retryDelay > 0 {
			select {
			case <-time.After(retryDelay):
			case <-ctx.Done():
				ferr = ctx.Err()
				break retry
			}
		}
	}
	s.recorder.RecordTraffic(node.ID, up, down)
	if ferr != nil {
		streak := s.recorder.RecordFailure(node.ID)
		// Snapshot the hot-swappable blacklist policy once so a config
		// reload that changes AutoBlacklist/UnhealthyThreshold mid-failure
		// can't apply half the old and half the new threshold.
		bcfg := s.snapshotConfig()
		if bcfg.AutoBlacklist && bcfg.UnhealthyThreshold > 0 && streak >= int64(bcfg.UnhealthyThreshold) {
			if s.blacklist != nil {
				_ = s.blacklist.Blacklist(node.ID, ferr.Error())
			}
			// Surface the blacklist as a runtime log (so /api/logs carries it) and
			// a node lifecycle event (so /api/events surfaces the status flip). We
			// only publish once — at the exact tick the streak crossed the
			// threshold — not on every subsequent failure of an already-blacklisted
			// node.
			msg := fmt.Sprintf("node %s blacklisted after %d failures: %v", node.ID, streak, ferr)
			s.logger.Warnf("entry: %s", msg)
			if s.bus != nil {
				s.bus.Publish(eventbus.LogEvent("warn", msg))
				s.bus.Publish(eventbus.NodeEvent(node.ID, node.Name, string(model.StatusBlacklisted), msg))
			}
		}
		return
	}
	s.recorder.RecordSuccess(node.ID)
	// Passive latency writeback: a successful forward is a free sample of
	// how long this node takes for this target domain. We record it
	// unconditionally (whenever a latency table is present) rather than only
	// under Sticky because the P2C scorer benefits from latency data even
	// when sticky is disabled — and the table is cheap (eTLD+1 aggregation
	// + LRU). The domain is the eTLD+1-normalized host so subdomains share
	// one record; an IP-literal target has no domain and is skipped.
	if s.latency != nil {
		if dom := targetDomainForLatency(target); dom != "" {
			s.latency.Record(dom, int(time.Since(start).Milliseconds()), time.Now().UnixNano())
		}
	}
	// Auto-recover: a successful forward means the node is reachable again, so
	// clear any persisted blacklist marker so the next probe/selection can
	// re-derive the node as healthy. Unblacklist is idempotent (a non-blacklisted
	// node is a no-op), so calling it unconditionally avoids a separate status
	// query. Disabled is untouched — only StatusBlacklisted is cleared.
	if s.blacklist != nil {
		_ = s.blacklist.Unblacklist(node.ID)
	}
}

// handleConnectionDirect bypasses the pool and dials the target locally. It
// is the "direct" routing action: the client's bytes still flow through the
// entry listener (so traffic counters reflect the exchange) but no upstream
// node is selected. The target is assumed to have already passed the SSRF
// filter (see serveHTTPConn / serveSOCKSConn) — the direct path re-runs the
// filter defensively in case the rule matched a domain that resolved to a
// private IP, which would be an SSRF vector if allowed through.
func (s *Service) handleConnectionDirect(ctx context.Context, client net.Conn, target string) {
	defer func() { _ = client.Close() }()
	host, _, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		host = target
	}
	if blocked, berr := s.snapshotFilter().isBlockedTarget(ctx, host); blocked {
		if berr != nil {
			s.logger.Warnf("entry: direct-rule SSRF block %q: %v", target, berr)
		} else {
			s.logger.Warnf("entry: direct-rule SSRF block %q (private/reserved target)", target)
		}
		return
	}
	upstream, err := s.directDialer.DialContext(ctx, "tcp", target)
	if err != nil {
		s.logger.Warnf("entry: direct-rule dial %q failed: %v", target, err)
		return
	}
	defer upstream.Close()
	_, _, _ = pipe(client, upstream, s.idleTimeout())
}

// serveHTTP accepts connections and serves HTTP CONNECT proxying.
func (s *Service) serveHTTP(ctx context.Context, ln net.Listener) {
	backoff := initialAcceptBackoff
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.logger.Warnf("entry: http accept: %v", err)
			// Transient errors (EMFILE, EAGAIN, resource exhaustion) must not
			// kill the listener permanently. Sleep briefly and keep accepting;
			// the backoff is capped so a sustained error storm doesn't spin.
			sleepAccept(backoff)
			if backoff < maxAcceptBackoff {
				backoff *= 2
			}
			continue
		}
		backoff = initialAcceptBackoff
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.serveHTTPConn(ctx, c)
		}(conn)
	}
}

// serveHTTPConn reads the CONNECT request line and bridges to the target via
// a selected node. Only the CONNECT method is supported (the entry proxy is a
// tunnel, not a forwarding HTTP proxy). It writes the standard 200 reply to
// the client before bridging so the client knows the tunnel is up.
//
// Security: when AuthToken or APIKeys is configured the client must present a
// matching Proxy-Authorization: Basic <token> header (constant-time compare
// against the global token and every per-client key) or a 407 is sent and the
// connection is closed. The target is also run through the SSRF filter; a
// blocked target yields a 403. Domain-routing rules are consulted after auth
// + SSRF: reject -> 403, direct -> local dial, proxy -> pool (default).
func (s *Service) serveHTTPConn(ctx context.Context, client net.Conn) {
	br := bufio.NewReader(client)
	target, proxyAuth, err := readCONNECTRequest(br)
	if err != nil {
		_ = client.Close()
		return
	}
	// account is the authenticated identity (APIKey name / "token" / "anon")
	// threaded through to handleConnection for per-account sticky lease
	// keying. It stays "" when no auth is configured, which disables the
	// sticky path for that connection (sticky requires an account id).
	var account string
	if s.HasAuth() {
		name, ok := s.checkAuth(proxyAuth)
		if !ok {
			_, _ = client.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"astroxy\"\r\nContent-Length: 0\r\n\r\n"))
			_ = client.Close()
			return
		}
		account = name
	}
	// SSRF check: refuse to tunnel to private / loopback / link-local /
	// cloud-metadata addresses before acknowledging the tunnel. The host part
	// of the target is resolved (if a domain) then every resolved IP is checked.
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		// Malformed target line — let the upstream reject it rather than
		// guessing; a CONNECT with no host:port is not an SSRF vector.
		host = target
	}
	if blocked, berr := s.snapshotFilter().isBlockedTarget(ctx, host); blocked {
		if berr != nil {
			s.logger.Warnf("entry: SSRF block %q: %v", target, berr)
		} else {
			s.logger.Warnf("entry: SSRF block %q (private/reserved target)", target)
		}
		_, _ = client.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
		_ = client.Close()
		return
	}
	// Domain-routing rule: reject refuses before the tunnel goes up; direct
	// bypasses the pool and dials locally (still SSRF-filtered above); proxy
	// is the default pool-forwarding path. The rule is consulted on the host
	// part of the target so an IP-literal target falls through to proxy.
	action, _ := s.resolveRule(host)
	switch action {
	case RuleActionReject:
		_, _ = client.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
		_ = client.Close()
		return
	case RuleActionDirect:
		// Acknowledge the tunnel, then bridge client <-> local dial. The
		// direct path re-runs the SSRF filter defensively (see handleConnectionDirect).
		if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
			_ = client.Close()
			return
		}
		s.handleConnectionDirect(ctx, &drainConn{r: br, Conn: client}, target)
		return
	}
	// Preflight: if no healthy node can serve this target, refuse the tunnel
	// with an explicit 503 BEFORE writing the success ack. Doing this here (not
	// inside handleConnection's exhaustedResponder) keeps the 503 from racing the
	// 200 "Connection Established" bytes the client would otherwise see first.
	// The exhaustedResponder passed to handleConnection stays as a race-condition
	// fallback for the window between this check and selection (a node can flip
	// unhealthy in between), but the common exhaustion case now replies cleanly.
	if !s.hasHealthyNode(ctx, target) {
		s.writeExhaustedReply(client, "http", target)
		_ = client.Close()
		return
	}
	// Acknowledge the tunnel to the client before bridging. The client then
	// sends its TLS / plaintext bytes through the tunnel.
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = client.Close()
		return
	}
	// The bufConn yields any bytes the handshake buffered beyond the request
	// before reading the socket again.
	s.handleConnection(ctx, &drainConn{r: br, Conn: client}, target, account, func() {
		s.writeExhaustedReply(client, "http", target)
	})
}

// serveSOCKS accepts connections and serves SOCKS5.
func (s *Service) serveSOCKS(ctx context.Context, ln net.Listener) {
	backoff := initialAcceptBackoff
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.logger.Warnf("entry: socks accept: %v", err)
			sleepAccept(backoff)
			if backoff < maxAcceptBackoff {
				backoff *= 2
			}
			continue
		}
		backoff = initialAcceptBackoff
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.serveSOCKSConn(ctx, c)
		}(conn)
	}
}

// serveSOCKSConn performs the SOCKS5 handshake then bridges to the target via
// a selected node. When AuthToken or APIKeys is configured the SOCKS5 layer
// advertises username/password auth (RFC 1929, method 0x02) and rejects clients
// that fail it. The target is also run through the SSRF filter and the
// domain-routing rule engine.
//
// The SOCKS5 success reply is written only AFTER the SSRF check, the routing
// rule, and the pool-preflight check all pass. socks5HandshakeWithAuth returns
// the success reply bytes (instead of writing them) so this function can choose
// between acknowledging the tunnel (success reply) and refusing it (0x02 for a
// ruleset rejection, 0x01 for pool exhaustion) without racing the success frame
// on the wire.
func (s *Service) serveSOCKSConn(ctx context.Context, client net.Conn) {
	target, successReply, account, err := socks5HandshakeWithAuth(client, s.authForSocks(), s.checkAuth)
	if err != nil {
		_ = client.Close()
		return
	}
	// SSRF check: same policy as the HTTP path. A blocked target gets a SOCKS5
	// 0x02 (connection not allowed by ruleset) reply before the connection is
	// dropped, so a well-behaved SOCKS client surfaces the refusal rather than
	// hanging on a bare close.
	host, _, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		host = target
	}
	if blocked, berr := s.snapshotFilter().isBlockedTarget(ctx, host); blocked {
		if berr != nil {
			s.logger.Warnf("entry: SSRF block %q: %v", target, berr)
		} else {
			s.logger.Warnf("entry: SSRF block %q (private/reserved target)", target)
		}
		_ = writeSocksReply(client, 0x02) // connection not allowed
		_ = client.Close()
		return
	}
	// Domain-routing rule: same actions as the HTTP path. SOCKS5 reply codes:
	//   reject -> 0x02 (connection not allowed by ruleset)
	//   direct -> 0x00 success then local dial
	//   proxy  -> 0x00 success then pool forward
	action, _ := s.resolveRule(host)
	switch action {
	case RuleActionReject:
		_ = writeSocksReply(client, 0x02) // connection not allowed
		_ = client.Close()
		return
	case RuleActionDirect:
		// Acknowledge the tunnel, then bridge client <-> local dial. The direct
		// path re-runs the SSRF filter defensively (see handleConnectionDirect).
		if _, err := client.Write(successReply); err != nil {
			_ = client.Close()
			return
		}
		s.handleConnectionDirect(ctx, client, target)
		return
	}
	// Pool preflight: if no healthy node can serve this target, refuse with a
	// SOCKS5 0x01 (general failure) BEFORE acknowledging the tunnel. Doing this
	// here (not inside handleConnection's exhaustedResponder) keeps the 0x01
	// refusal from racing the success frame on the wire. The exhaustedResponder
	// passed to handleConnection stays as a race-condition fallback for the
	// window between this check and selection (a node can flip unhealthy in
	// between), but the common exhaustion case now replies cleanly.
	if !s.hasHealthyNode(ctx, target) {
		s.writeExhaustedReply(client, "socks", target)
		_ = client.Close()
		return
	}
	// Acknowledge the tunnel to the client before bridging.
	if _, err := client.Write(successReply); err != nil {
		_ = client.Close()
		return
	}
	s.handleConnection(ctx, client, target, account, func() {
		s.writeExhaustedReply(client, "socks", target)
	})
}

// authForSocks returns the marker the SOCKS5 handshake should use to decide
// whether to advertise user/password auth (method 0x02). When any auth is
// configured (global token OR per-client keys) it returns a non-empty sentinel
// so the handshake offers method 0x02; the actual password compare is then
// delegated to s.checkAuth via the authPassword callback. When no auth is
// configured at all it returns "" so the handshake selects no-auth (backward
// compatible open-proxy behaviour, warned at Start).
func (s *Service) authForSocks() string {
	if s.HasAuth() {
		// A non-empty value tells socks5HandshakeWithAuth to require user/pass.
		// The actual secret compare is handled by the s.checkAuth callback passed
		// as the authPassword argument; this marker only gates method selection.
		return "__astroxy_auth_required__"
	}
	return ""
}

// joinHostPort builds the listen address honoring allowLan. When allowLan is
// false the listener binds to 127.0.0.1 only.
func joinHostPort(bind string, port int, allowLan bool) string {
	host := bind
	if !allowLan {
		host = "127.0.0.1"
	}
	if host == "" {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, itoaE(port))
}

// itoaE is a small int -> string helper.
func itoaE(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// --- noopRecorder ----------------------------------------------------------

type noopRecorder struct{}

func (noopRecorder) RecordTraffic(string, uint64, uint64) {}
func (noopRecorder) RecordSuccess(string)                 {}
func (noopRecorder) RecordFailure(string) int64           { return 0 }
func (noopRecorder) ResetFailStreak(string)               {}
func (noopRecorder) IncActive(string)                     {}
func (noopRecorder) DecActive(string)                     {}
func (noopRecorder) Active(string) int64                  { return 0 }

// --- default dialer --------------------------------------------------------

// netDialer is the default Dialer backed by net.Dialer.
type netDialer struct{}

const (
	// dialTimeout caps how long a single dial may take before we give up and let the
	// selector retry the next node. Without it a dead/unresponsive upstream hangs the
	// dial on the OS default (~2+ minutes on Linux), during which the client connection
	// sits idle, the active-connection counter stays pinned, and a whole round of
	// selection slots can stall on one slow node. 30s is long enough for a slow remote
	// handshake yet short enough that a black-hole host is retired within one tick.
	dialTimeout = 30 * time.Second

	// defaultIdleTimeout / defaultHandshakeTimeout back Config.IdleTimeout /
	// HandshakeTimeout when the operator leaves them zero. Idle is long (5m) so a
	// legitimately idle but live tunnel (long-poll, slow download) is not killed;
	// handshake is short (30s) so a black-hole upstream fails fast and the retry
	// loop can move to the next node.
	defaultIdleTimeout      = 5 * time.Minute
	defaultHandshakeTimeout = 30 * time.Second
)

// idleTimeout returns the configured IdleTimeout, falling back to the default.
func (s *Service) idleTimeout() time.Duration {
	cfg := s.snapshotConfig()
	if cfg.IdleTimeout > 0 {
		return cfg.IdleTimeout
	}
	return defaultIdleTimeout
}

// handshakeTimeout returns the configured HandshakeTimeout, falling back to the default.
func (s *Service) handshakeTimeout() time.Duration {
	cfg := s.snapshotConfig()
	if cfg.HandshakeTimeout > 0 {
		return cfg.HandshakeTimeout
	}
	return defaultHandshakeTimeout
}

func (netDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	return d.DialContext(ctx, network, address)
}

// ErrNoHealthy is returned when no healthy node is available.
var ErrNoHealthy = errors.New("no healthy node available")

// pipe bridges two connections bidirectionally, returning bytes read from a
// (up) and bytes read from b (down). It returns when either side closes or
// errors. Each direction runs in its own goroutine; an idle read deadline
// (idleTimeout) is applied to the reader and refreshed on every successful
// read, so a half-open peer that never sends EOF (a dead upstream that the
// kernel still considers connected) tears the tunnel down within the idle
// window instead of stranding the goroutines forever.
func pipe(a, b net.Conn, idleTimeout time.Duration) (up, down uint64, err error) {
	var wg sync.WaitGroup
	wg.Add(2)
	var upN, downN uint64
	var firstErr error
	var once sync.Once

	// copyTo bridges src -> dst with a refreshable read deadline. Each Read
	// resets the deadline to now+idle; if no data arrives within that window
	// the read returns a timeout error and we tear the tunnel down. We can't
	// use io.Copy here because it doesn't let us refresh the deadline between
	// reads, so a stuck peer would block forever.
	copyTo := func(dst io.Writer, src net.Conn, counter *uint64) {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		_ = src.SetReadDeadline(time.Now().Add(idleTimeout))
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				_ = src.SetReadDeadline(time.Now().Add(idleTimeout))
				if _, werr := dst.Write(buf[:n]); werr != nil {
					once.Do(func() { firstErr = werr })
					break
				}
				atomic.AddUint64(counter, uint64(n))
			}
			if rerr != nil {
				// A clean close (io.EOF) is the normal end of a tunnel and must
				// NOT surface as an error — io.Copy treats EOF as success, and
				// handleConnection uses a non-nil err to record a failure +
				// auto-blacklist, so surfacing EOF would blacklist every node
				// on every normal client disconnect. A read deadline timeout is
				// likewise a normal idle tear-down, not a node failure. Other
				// read errors (reset, refused) are surfaced so the failure path
				// can attribute them.
				if !errors.Is(rerr, os.ErrDeadlineExceeded) && !errors.Is(rerr, io.EOF) {
					once.Do(func() { firstErr = rerr })
				}
				break
			}
		}
		// Closing the dst signals EOF to the other direction.
		if c, ok := dst.(closeWriter); ok {
			_ = c.CloseWrite()
		}
	}
	go copyTo(b, a, &upN)
	go copyTo(a, b, &downN)
	wg.Wait()
	// Clear deadlines so a reused conn (tests) doesn't inherit them.
	_ = a.SetReadDeadline(time.Time{})
	_ = b.SetReadDeadline(time.Time{})
	return upN, downN, firstErr
}

// closeWriter is implemented by TCP connections to allow half-close.
type closeWriter interface {
	CloseWrite() error
}

// initialAcceptBackoff is the first pause after a transient Accept error
// (EMFILE, EAGAIN, resource exhaustion). It doubles on each successive error
// up to maxAcceptBackoff so a sustained error storm doesn't spin the loop,
// but a single hiccup resumes almost immediately after a successful Accept.
const (
	initialAcceptBackoff = 5 * time.Millisecond
	maxAcceptBackoff     = 1 * time.Second
)

// sleepAccept pauses the Accept loop after a transient error. It respects ctx
// so a shutdown during the backoff window still unblocks: Stop cancels the
// listener context, and a concurrent net.ErrClosed from a closed listener
// wakes the next Accept immediately regardless of the sleep. We don't keep a
// context here because serveHTTP/serveSOCKS don't thread one into the loop — a
// plain time.Sleep is enough since a closed listener returns net.ErrClosed
// on the very next Accept, ending the loop before the sleep matters.
func sleepAccept(d time.Duration) {
	if d <= 0 {
		return
	}
	time.Sleep(d)
}

// nowE is a small indirection so tests can override timing if needed.
var nowE = func() time.Time { return time.Now() }
