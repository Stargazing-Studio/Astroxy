// Package entry implements the proxy entry listeners: an HTTP CONNECT proxy on
// httpPort and a SOCKS5 proxy on socksPort. It selects a healthy upstream node
// via a configurable strategy, forwards the client connection through it,
// records per-node traffic + success/failure counters, and auto-blacklists a
// node after `unhealthyThreshold` consecutive failures.
//
// The package is behind interfaces so tests can stub the node source, the
// forwarder and the metrics/blacklist side effects without opening real
// sockets. With no dedicated ports or enabled range, Start is a no-op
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
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/latency"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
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
	Scenarios          []model.ScenarioTemplate
	HedgeDelay         time.Duration
	DynamicRouting     bool
	MaxDynamicSessions int
	Profiles           []config.ListenerProfile
	BindAddress        string
	HTTPPort           int
	SOCKSPort          int
	AllowLan           bool
	EnableMultiPort    bool
	PortRangeStart     int
	PortRangeEnd       int
	Strategy           string
	PreferredRegions   string
	MaxRetries         int
	RetryDelayMs       int
	UnhealthyThreshold int
	AutoBlacklist      bool

	// AuthToken, when non-empty, requires clients to authenticate on the entry
	// listener: HTTP CONNECT clients send Proxy-Authorization: Basic <base64(username:token)>,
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

	// HandshakeTimeout bounds upstream setup across retries, excluding established tunnels.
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
	Enabled             bool
	TTLSeconds          int
	LoadBalanceStrategy string
	LeaseStorePath      string
}

// APIKey is a named per-client entry authentication key. The Name is a
// human-readable label surfaced in logs/metrics; the Key is the secret clients
// present. Names are unique within the list (validated by the config layer).
type APIKey struct {
	KeyHash string
	Policy  *config.ClientPolicy
	ID      string
	Name    string
	Key     string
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
	usage          *usage.Ledger
	clients        clientRuntime
	feedback       feedbackState
	logs           *logbuf.Buffer
	liveMu         sync.Mutex
	live           map[string]*liveConnection
	engine         proxydial.OutboundEngine
	dynamicMu      sync.Mutex
	profileName    string
	profileID      string
	profileErr     error
	profiles       []*Service
	leaseStore     sticky.LeaseStore
	verifyProxyTLS bool
	proxyPolicy    *netguard.Policy
	activeNodesMu  sync.Mutex
	activeNodes    map[string]int
	cfg            Config
	source         NodeSource
	selector       Selector
	forwarder      Forwarder
	recorder       Recorder
	blacklist      Blacklister
	filter         targetFilterConfig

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

	lifecycleMu sync.Mutex
	mu          sync.Mutex
	listeners   []boundListener
	wg          sync.WaitGroup
	cancel      context.CancelFunc

	// conns tracks every accepted client connection (holding its raw listener
	// socket, not the polling wrapper) so Stop / ctx cancel can force-close
	// sockets whose handlers are blocked mid-handshake. Without this a client
	// that connects and never finishes the handshake pins its handler and
	// Stop's wg.Wait blocks forever.
	connsMu sync.Mutex
	conns   map[net.Conn]struct{}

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

func WithProxyPolicy(p *netguard.Policy) Option {
	return func(s *Service) { s.proxyPolicy = p }
}

func WithTLSVerification(required bool) Option {
	return func(s *Service) { s.verifyProxyTLS = required }
}

func WithEngine(engine proxydial.OutboundEngine) Option {
	return func(s *Service) { s.engine = engine }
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
		s.leaseStore = ls
		s.sticky = sticky.NewLeaseTableWithStore(ls)
	}
}

// RestoreLeases reloads the persisted lease snapshot from the configured
// store into the in-memory table. It is a no-op (returns nil) when no store
// was injected. Must be called before Start so the rebuild does not race the
// decision path. A Restore failure is non-fatal: the table is left empty and
// the service continues with fresh lease creation.
func (s *Service) RestoreLeases(ctx context.Context) error {
	err := s.sticky.Restore(ctx)
	s.migrateClientLeases(s.snapshotConfig().APIKeys)
	for _, child := range s.profiles {
		err = errors.Join(err, child.RestoreLeases(ctx))
	}
	return errors.Join(err, s.profileErr)
}

// PersistLeases writes a full snapshot of the live leases to the configured
// store. It is a no-op (returns nil) when no store was injected. Safe to call
// concurrently with the decision path (Persist snapshots lock-free then
// writes outside the table mutex).
func (s *Service) PersistLeases(ctx context.Context) error {
	err := s.sticky.Persist(ctx)
	for _, child := range s.profiles {
		err = errors.Join(err, child.PersistLeases(ctx))
	}
	return err
}

// LeaseLoadStats returns the per-egress-IP active-lease counter, used by the
// scheduler's lease-aware reaper to retain expired nodes that still serve live
// sticky leases. Returns nil when sticky is disabled (the lease table is still
// constructed, but callers should treat nil as "no retention" and wire
// scheduler.WithLeaseLookup(nil) so the reaper falls back to DeleteStale). The
// returned sticky.LoadStats is safe to call concurrently with lease mutations.
func (s *Service) LeaseLoadStats() sticky.LoadStats {
	return combinedLeaseStats{s}
}

// UpdateAPIKeys replaces the per-client API key set at runtime (called by the
// API layer when keys are added/removed). A connection that already fetched
// the old snapshot keeps using it; the next connection sees the new keys.
func (s *Service) UpdateAPIKeys(keys []APIKey) {
	cp := make([]APIKey, len(keys))
	copy(cp, keys)
	old := s.snapshotConfig().APIKeys
	s.cfgMu.Lock()
	s.cfg.APIKeys = cp
	s.cfgMu.Unlock()
	s.closeChangedClients(old, cp)
	s.migrateClientLeases(old)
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

// UpdateConfig applies runtime policy to new connections; listeners keep their bound addresses.
// Global and per-client credentials change together; rules use UpdateRules.
func (s *Service) UpdateConfig(cfg Config) {
	cfg.PreferredRegions, _ = geo.NormalizeRegionPreference(cfg.PreferredRegions)
	oldClients := s.snapshotConfig().APIKeys
	s.cfgMu.Lock()
	s.cfg = cfg
	s.cfg.APIKeys = append([]APIKey(nil), cfg.APIKeys...)
	s.cfg.Rules = append([]RuleConfig(nil), cfg.Rules...)
	s.selector = NewSelector(cfg.Strategy)
	s.filter = targetFilterConfig{
		allowPrivate: cfg.AllowPrivateTargets,
		resolveHost:  s.filter.resolveHost, // preserve a test-injected resolver
	}
	// Keep existing leases and latency samples.
	s.stickyCfg = cfg.Sticky
	s.cfgMu.Unlock()
	s.closeChangedClients(oldClients, cfg.APIKeys)
	s.migrateClientLeases(oldClients)
	s.updateProfileDefaults(cfg)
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
	keys := s.snapshotConfig().APIKeys
	for _, k := range keys {
		if k.matches(presented) && k.Policy.Allows("distribute", time.Now()) {
			return k.Name, true
		}
	}
	return "", false
}

// HasAuth reports whether any authentication is configured (global token OR
// per-client keys). Used by Start to decide whether to log the open-proxy
// warning.
func (s *Service) HasAuth() bool {
	cfg := s.snapshotConfig()
	return cfg.AuthToken != "" || len(cfg.APIKeys) > 0
}

// New constructs a Service. A nil recorder is safe (no-op); a nil forwarder
// uses the default TCP bridging forwarder.
func New(cfg Config, source NodeSource, opts ...Option) *Service {
	cfg.PreferredRegions, _ = geo.NormalizeRegionPreference(cfg.PreferredRegions)
	cfg.APIKeys = append([]APIKey(nil), cfg.APIKeys...)
	s := &Service{
		cfg:          cfg,
		source:       source,
		selector:     NewSelector(cfg.Strategy),
		filter:       targetFilterConfig{allowPrivate: cfg.AllowPrivateTargets},
		rules:        newRuleEngine(cfg.Rules),
		directDialer: netDialer{},
		sticky:       sticky.NewLeaseTable(),
		latency:      latency.NewTable(0, 0),
		stickyCfg:    cfg.Sticky,
		conns:        map[net.Conn]struct{}{},
	}
	for _, o := range opts {
		o(s)
	}
	if s.recorder == nil {
		s.recorder = metrics.New(1)
	}
	if s.forwarder == nil {
		s.forwarder = &tcpForwarder{dialer: netDialer{}}
	}
	if s.directDialer == nil {
		s.directDialer = netDialer{}
	}
	s.buildProfiles(cfg, opts)
	return s
}

// trackConn registers c so Stop / ctx cancel can force-close it, and returns a
// wrapper that unblocks a blocked Read once Stop begins. The returned release
// func unregisters and closes the socket and must be deferred by the handler.
func (s *Service) trackConn(c net.Conn) (net.Conn, func()) {
	w := &connWrapper{Conn: c, done: make(chan struct{})}
	s.connsMu.Lock()
	s.conns[c] = struct{}{}
	s.connsMu.Unlock()
	release := func() {
		_ = w.Close()
		s.connsMu.Lock()
		delete(s.conns, c)
		s.connsMu.Unlock()
	}
	return w, release
}

// closeTrackedConns force-closes every tracked connection. Called when the
// listener context is cancelled so a handler stuck in a handshake read returns.
func (s *Service) closeTrackedConns() {
	s.connsMu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.connsMu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// connWrapper wraps an accepted connection so a Read blocked in a handshake can
// be unblocked by Stop. When the caller has NOT set its own read deadline the
// wrapper polls on a short deadline and re-checks the done channel each time it
// fires; Close closes done (once) and the socket, so a blocked Read returns
// rather than waiting for the peer.
//
// When the caller HAS set a read deadline (the inbound handshake timeout, or the
// pipe idle timeout) the wrapper delegates the read unchanged. The polling
// deadline must not overwrite it, or the caller's timeout would never fire and a
// silent client would pin its handler forever.
type connWrapper struct {
	net.Conn
	done      chan struct{}
	closeOnce sync.Once

	mu       sync.Mutex
	deadline time.Time
}

// SetReadDeadline records the caller's deadline and forwards it. A zero time
// means "no deadline" and re-enables the polling loop; any non-zero value
// switches Read to a straight delegation so the deadline can actually expire.
func (c *connWrapper) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *connWrapper) Read(p []byte) (int, error) {
	c.mu.Lock()
	callerDeadline := c.deadline
	c.mu.Unlock()
	if !callerDeadline.IsZero() {
		return c.Conn.Read(p)
	}
	for {
		_ = c.Conn.SetReadDeadline(time.Now().Add(connPollInterval))
		n, err := c.Conn.Read(p)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			select {
			case <-c.done:
				return 0, net.ErrClosed
			default:
				continue
			}
		}
		return n, err
	}
}

func (c *connWrapper) Close() error {
	c.closeOnce.Do(func() { close(c.done) })
	return c.Conn.Close()
}

func (c *connWrapper) CloseWrite() error {
	if writer, ok := c.Conn.(closeWriter); ok {
		return writer.CloseWrite()
	}
	return nil
}

func (s *Service) checkAuth(presented string) (string, bool) {
	return s.snapshotConfig().checkAuth(presented)
}

// One snapshot for both the auth requirement and credential comparison.
func (cfg Config) checkAuth(presented string) (string, bool) {
	if cfg.AuthToken == "" && len(cfg.APIKeys) == 0 {
		return "anon", true
	}
	if cfg.AuthToken != "" && constTimeEq([]byte(cfg.AuthToken), []byte(presented)) {
		return "token", true
	}
	for _, k := range cfg.APIKeys {
		if k.matches(presented) && k.Policy.Allows("entry", time.Now()) {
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

func (s *Service) selectConnectionNode(ctx context.Context, target, account string) (model.Proxy, bool) {
	if s.source == nil {
		return model.Proxy{}, false
	}
	if targetID := s.pinnedNodeID(target); targetID != "" {
		if node, err := s.source.NodeByID(ctx, targetID); err == nil && node.ID != "" && len(s.feedbackCandidates(ctx, s.clientCandidates(ctx, []model.Proxy{node}, account), target, account)) > 0 && routeFromContext(ctx).matches(node) {
			if routeFromContext(ctx).Active {
				return s.stickySelectContext(ctx, target, account, []model.Proxy{node})
			}
			return node, true
		}
	}
	nodes, err := s.source.HealthyNodes(ctx)
	if err != nil {
		return model.Proxy{}, false
	}
	return s.stickySelectContext(ctx, target, account, nodes)
}

// writeExhaustedReply runs before the protocol's success response.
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
// exhaustedResponder, when non-nil, reports an empty pool before forwarding.
func (s *Service) handleConnection(ctx context.Context, client net.Conn, target string, account string, exhaustedResponder func()) {
	defer func() { _ = client.Close() }()
	node, ok := s.selectConnectionNode(ctx, target, account)
	if !ok {
		if exhaustedResponder != nil {
			exhaustedResponder()
		}
		return
	}
	s.forwardConnection(ctx, client, node, target, account)
}

func (s *Service) forwardConnection(ctx context.Context, client net.Conn, node model.Proxy, target, account string) {
	ctx, finish := s.beginConnection(ctx, client)
	defer finish()
	s.identifyConnection(ctx, account, target)
	if s.engine != nil {
		ctx = proxydial.WithEngine(ctx, s.engine)
	}
	ctx = proxydial.WithTLSVerification(ctx, s.verifyProxyTLS)
	if s.proxyPolicy != nil {
		ctx = netguard.WithPolicy(ctx, s.proxyPolicy)
	}
	// Thread the hot-path timeouts through the context so the default
	// forwarder (which the Service does not hold a back-reference to) can apply
	// the same idle / handshake deadlines the direct path uses. This keeps the
	// forwarder interface free of Service-specific parameters.
	ctx = context.WithValue(ctx, idleTimeoutKey{}, s.idleTimeout())
	handshakeTimeout := s.handshakeTimeout()
	ctx = context.WithValue(ctx, handshakeTimeoutKey{}, handshakeTimeout)
	connectDeadline := time.Now().Add(handshakeTimeout)
	ctx = context.WithValue(ctx, connectDeadlineKey{}, connectDeadline)
	// Per-attempt connect-time sample the forwarder fills in; the success path
	// records it as this node's latency for the target domain.
	sample := &forwardSample{}
	ctx = context.WithValue(ctx, forwardSampleKey{}, sample)

	cfg := s.snapshotConfig()
	maxRetries := cfg.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	retryDelay := time.Duration(cfg.RetryDelayMs) * time.Millisecond

	// Active-connection accounting is paired per attempt via a single-slot
	// marker: inc marks the node currently being attempted and dec clears that
	// exact marker. Reading the marker (rather than a captured node.ID) in the
	// deferred dec keeps Inc/Dec balanced even when a retry rotates A→B.
	activeID := ""
	inc := func(id string) { s.changeActiveNode(id, 1); s.recorder.IncActive(id); activeID = id }
	dec := func() {
		if activeID != "" {
			s.changeActiveNode(activeID, -1)
			s.recorder.DecActive(activeID)
			activeID = ""
		}
	}
	inc(node.ID)
	defer dec()

	var up, down uint64
	var ferr error
	// failed tracks node IDs that have already failed on this connection so a
	// retry never re-selects a known-bad node. Without it a multi-node pool
	// could rotate back onto a node that just failed, and a single-node pool
	// broke immediately because next.ID == node.ID was always true (M2).
	failed := make(map[string]struct{})
	var recorded bool
	var start time.Time
	recordEstablished := func() {
		if recorded {
			return
		}
		recorded = true
		liveEstablished(ctx, node)
		if c := liveFrom(ctx); c != nil {
			info := c.snapshot()
			s.issueReceipt(info.ID, info.ClientID, node.ID, target)
		}
		s.connectionLog(ctx, "info", "upstream connected", "active")
		s.recorder.RecordSuccess(node.ID)
		if s.latency != nil {
			if dom := targetDomainForLatency(target); dom != "" {
				s.latency.RecordLatency(node.ID, node.EgressIP, dom, forwardLatencySample(ctx, int(time.Since(start).Milliseconds())), time.Now().UnixNano())
			}
		}
	}
	sample.onEstablished = recordEstablished
retry:
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil || !time.Now().Before(connectDeadline) {
			return
		}
		if activeID == "" {
			inc(node.ID)
		}
		sample.connectMs = 0
		sample.established = false
		sample.trafficReported = false
		sample.traffic = func(up, down uint64) { s.recorder.RecordTraffic(node.ID, up, down); liveTraffic(ctx, up, down) }
		start = time.Now()
		remaining := maxRetries - attempt + 1
		failureRecorded := false
		if native, ok := s.forwarder.(*tcpForwarder); ok && cfg.HedgeDelay > 0 && remaining > 1 {
			dec()
			selectionCtx, cancel := context.WithDeadline(ctx, connectDeadline)
			alternate, hasAlternate := s.hedgeCandidate(selectionCtx, node, target, account, failed)
			cancel()
			batch := 1
			if hasAlternate && cfg.HedgeDelay < time.Until(connectDeadline)*2/time.Duration(remaining) {
				batch = 2
			} else {
				alternate = model.Proxy{}
			}
			attemptCtx := context.WithValue(ctx, connectDeadlineKey{}, attemptDeadline(connectDeadline, remaining, batch))
			result, used := s.connectRace(attemptCtx, native, node, alternate, target, cfg.HedgeDelay, failed)
			attempt += used - 1
			ferr = result.err
			failureRecorded = true
			if ferr == nil {
				node = result.node
				inc(node.ID)
				result.release()
				if account != "" {
					s.stickySelectContext(ctx, target, account, []model.Proxy{node})
				}
				start = result.started
				up, down, ferr = native.forwardConnected(ctx, client, result.conn, start)
			}
		} else {
			liveAttempt(ctx, node)
			attemptCtx := context.WithValue(ctx, connectDeadlineKey{}, attemptDeadline(connectDeadline, remaining, 1))
			up, down, ferr = s.forwarder.Forward(attemptCtx, client, node, target)
		}
		if ferr == nil {
			break
		}
		if ctx.Err() == nil {
			s.connectionLog(ctx, "warn", "upstream attempt failed", "connect")
		}
		if !sample.trafficReported {
			s.recorder.RecordTraffic(node.ID, up, down)
		}
		if ctx.Err() != nil {
			return
		}
		tunnel, acknowledged := client.(*tunnelReplyConn)
		if sample.established || up > 0 || down > 0 || acknowledged && tunnel.started.Load() {
			return
		}
		if !failureRecorded {
			s.recordNodeFailure(node, ferr)
		}
		failed[node.ID] = struct{}{}
		if attempt >= maxRetries {
			return
		}
		// Retry through the SAME sticky-aware selection the initial pick used,
		// so a failure rotates to another node sharing the account's egress IP
		// and updates the lease, instead of silently moving to a different IP
		// while the lease still names the failed node.
		selectionCtx, cancelSelection := context.WithDeadline(ctx, connectDeadline)
		next, ok := s.selectRetryNode(selectionCtx, target, account, failed, node)
		cancelSelection()
		if !ok {
			break
		}
		if next.ID != node.ID {
			dec()
			node = next
			inc(node.ID)
		}
		if retryDelay > 0 {
			delay := min(retryDelay, max(0, time.Until(connectDeadline))/time.Duration(maxRetries-attempt+1))
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				ferr = ctx.Err()
				break retry
			}
		}
	}
	if !sample.trafficReported {
		s.recorder.RecordTraffic(node.ID, up, down)
	}
	if ferr != nil {
		return
	}
	if tunnel, ok := client.(*tunnelReplyConn); ok {
		if err := tunnel.establish(); err != nil {
			return
		}
	}
	recordEstablished()

}

// stickySelect picks a node from candidates (already filtered healthy nodes)
// using the sticky lease table when sticky is enabled and an account is
// present; otherwise it falls back to the configured selector. It is the single
// selection path shared by the initial pick and the retry rotation, so a retry
// honours the same same-egress-IP preference and updates the lease as the
// initial selection. Returns ok=false when nothing can be selected.
func (s *Service) stickySelect(target, account string, candidates []model.Proxy) (model.Proxy, bool) {
	return s.stickySelectContext(context.Background(), target, account, candidates)
}

func (s *Service) stickySelectContext(ctx context.Context, target, account string, candidates []model.Proxy) (model.Proxy, bool) {
	candidates = s.feedbackCandidates(ctx, s.clientCandidates(ctx, candidates, account), target, account)
	candidates = routeCandidates(ctx, candidates)
	if len(candidates) == 0 {
		return model.Proxy{}, false
	}
	region := s.snapshotConfig().PreferredRegions
	if region != "" && region != "Any" {
		matched := 0
		for _, node := range candidates {
			if geo.RegionOf(node.Country) == region {
				candidates[matched] = node
				matched++
			}
		}
		if matched > 0 {
			candidates = candidates[:matched]
		}
	}
	dom := targetDomainForLatency(target)
	route := routeFromContext(ctx)
	account = s.clientID(account)
	sc := s.snapshotStickyCfg()
	if s.leaseCooled(account, target, route) {
		return s.feedbackOverrideNode(account, target, route, candidates)
	}
	if sc.Enabled || route.Session != "" || s.snapshotConfig().Strategy == StrategyWeighted {
		now := time.Now()
		passive, _ := s.recorder.(interface{ ForwardReliability(string) float64 })
		for i := range candidates {
			factor := candidates[i].Stability.Reliability(now)
			if passive != nil {
				factor = min(factor, passive.ForwardReliability(candidates[i].ID))
			}
			candidates[i].SelectionReliability = factor
		}
	}
	if route.Active && (route.Session != "" || sc.Enabled) {
		if route.TTL == 0 {
			route.TTL = sc.TTLSeconds
			if route.TTL <= 0 {
				route.TTL = 600
			}
		}
		return s.dynamicSelect(route, account, target, candidates)
	}
	if sc.Enabled && account != "" {
		view := newEntryNodeViewFromProxies(candidates)
		nowNs := time.Now().UnixNano()
		ttlNs := int64(sc.TTLSeconds) * int64(time.Second)
		picker := wrapP2C(dom, s.latency, stickyLoadAsRouting{s.sticky.Stats()}, routingStrategy(sc.LoadBalanceStrategy), nowNs, nil)
		if res, err := s.sticky.DecideStickyLease(view, account, dom, nowNs, ttlNs, picker); err == nil {
			for _, p := range candidates {
				if p.ID == res.Lease.NodeID {
					return p, true
				}
			}
		}
	}
	// Snapshot the selector under cfgMu so a concurrent UpdateConfig (strategy
	// change) cannot tear the read.
	selector := s.snapshotSelector()
	if _, ok := selector.(*leastConnectionsSelector); ok {
		for i := range candidates {
			candidates[i].ActiveConnections = int(s.recorder.Active(candidates[i].ID))
		}
	}
	return selector.Select(candidates)
}

// selectRetryNode re-selects a node after a failed forward through the same
// sticky-aware path as the initial pick. exclude holds node IDs already failed
// on this connection. When every healthy node has failed it returns current so
// the single-node retry path still applies.
func (s *Service) selectRetryNode(ctx context.Context, target, account string, exclude map[string]struct{}, current model.Proxy) (model.Proxy, bool) {
	nodes, err := s.source.HealthyNodes(ctx)
	if err != nil || len(nodes) == 0 {
		return model.Proxy{}, false
	}
	nodes = s.feedbackCandidates(ctx, s.clientCandidates(ctx, routeCandidates(ctx, nodes), account), target, account)
	candidates := make([]model.Proxy, 0, len(nodes))
	for _, n := range nodes {
		if _, bad := exclude[n.ID]; bad {
			continue
		}
		candidates = append(candidates, n)
	}
	if len(candidates) == 0 {
		for _, n := range nodes {
			if n.ID == current.ID {
				return n, true
			}
		}
		return model.Proxy{}, false
	}
	return s.stickySelectContext(ctx, target, account, candidates)
}

// handleConnectionDirect bypasses the pool and dials the target locally. It
// is the "direct" routing action: the client's bytes still flow through the
// entry listener (so traffic counters reflect the exchange) but no upstream
// node is selected. The target is assumed to have already passed the SSRF
// filter (see serveHTTPConn / serveSOCKSConn) — the direct path re-runs the
// filter defensively in case the rule matched a domain that resolved to a
// private IP, which would be an SSRF vector if allowed through.
func (s *Service) handleConnectionDirect(ctx context.Context, client net.Conn, target string) {
	ctx, finish := s.beginConnection(ctx, client)
	defer finish()
	defer func() { _ = client.Close() }()
	host, _, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		host = target
	}
	if blocked, berr := s.checkTarget(ctx, host); blocked {
		if berr != nil {
			s.logger.Warnf("entry: direct-rule target resolution failed for %q: %v", target, berr)
		} else {
			s.logger.Warnf("entry: direct-rule SSRF block %q (private/reserved target)", target)
		}
		return
	}
	dialCtx, cancel := context.WithTimeout(ctx, s.handshakeTimeout())
	if !s.snapshotFilter().allowPrivate {
		dialCtx = netguard.WithPolicy(dialCtx, &netguard.Policy{})
	}
	upstream, err := s.directDialer.DialContext(dialCtx, "tcp", target)
	cancel()
	if err != nil {
		s.logger.Warnf("entry: direct-rule dial %q failed: %v", target, err)
		return
	}
	defer upstream.Close()
	liveEstablished(ctx, model.Proxy{ID: "direct", Name: "DIRECT"})
	_, _, _ = pipeContext(ctx, client, upstream, s.idleTimeout(), func(up, down uint64) { liveTraffic(ctx, up, down) })
}

// serveHTTPConn reads the CONNECT request line and bridges to the target via
// a selected node. The 200 reply follows successful upstream setup.
//
// Security: when AuthToken or APIKeys is configured the client must present a
// matching Proxy-Authorization: Basic <base64(username:token)> header (constant-time compare
// against the global token and every per-client key) or a 407 is sent and the
// connection is closed. The target is also run through the SSRF filter; a
// blocked target yields a 403. Domain-routing rules are consulted after auth
// + SSRF: reject -> 403, direct -> local dial, proxy -> pool (default).
func (s *Service) serveHTTPConn(ctx context.Context, client net.Conn) {
	// Wrap in the size-capped reader BEFORE bufio so an unterminated request
	// line cannot grow the buffer without bound (readCONNECTRequest's own
	// per-line cap only runs once a line completes).
	br := bufio.NewReader(newHandshakeReader(client, maxHandshakeHeaderBytes))
	// Bound the inbound handshake: a client that connects and never sends a
	// complete request would otherwise pin this handler (and Stop's wg.Wait)
	// forever. Cleared once the request is parsed so the tunnel is not
	// deadline-bound.
	_ = client.SetReadDeadline(time.Now().Add(inboundHandshakeTimeout))
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func(watchCtx context.Context, watchClient net.Conn) {
		select {
		case <-watchCtx.Done():
			_ = watchClient.Close()
		case <-stopWatch:
		}
	}(ctx, client)
	target, proxyAuth, err := readCONNECTRequest(br)
	if err != nil {
		_ = client.Close()
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	// account is the authenticated identity (APIKey name / "token" / "anon")
	// threaded through to handleConnection for per-account sticky lease
	// keying. It stays "" when no auth is configured, which disables the
	// sticky path for that connection (sticky requires an account id).
	var account string
	authCfg := s.snapshotConfig()
	if authCfg.AuthToken != "" || len(authCfg.APIKeys) > 0 {
		name, ok := authCfg.checkHTTPAuth(proxyAuth)
		if !ok {
			_, _ = client.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"astroxy\"\r\nContent-Length: 0\r\n\r\n"))
			_ = client.Close()
			return
		}
		account = name
	}
	route, routeErr := s.httpRoute(authCfg, proxyAuth)
	ctx, releaseClient, policyErr := s.authorizeClient(ctx, account, target)
	if policyErr != nil {
		_, _ = client.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
		_ = client.Close()
		return
	}
	defer releaseClient()
	s.identifyConnection(ctx, account, target)
	if routeErr != nil {
		_, _ = client.Write([]byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
		_ = client.Close()
		return
	}
	var selectionErr error
	route.failure = &selectionErr
	ctx = context.WithValue(ctx, routeKey{}, route)
	// SSRF check: refuse to tunnel to private / loopback / link-local /
	// cloud-metadata addresses before acknowledging the tunnel. The host part
	// of the target is resolved (if a domain) then every resolved IP is checked.
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		// Malformed target line — let the upstream reject it rather than
		// guessing; a CONNECT with no host:port is not an SSRF vector.
		host = target
	}
	if blocked, berr := s.checkTarget(ctx, host); blocked {
		status := "403 Forbidden"
		if berr != nil {
			s.logger.Warnf("entry: target resolution failed for %q: %v", target, berr)
			status = "502 Bad Gateway"
			var netErr net.Error
			if errors.Is(berr, context.DeadlineExceeded) || (errors.As(berr, &netErr) && netErr.Timeout()) {
				status = "504 Gateway Timeout"
			}
		} else {
			s.logger.Warnf("entry: SSRF block %q (private/reserved target)", target)
		}
		_, _ = fmt.Fprintf(client, "HTTP/1.1 %s\r\nContent-Length: 0\r\n\r\n", status)
		_ = client.Close()
		return
	}
	// Domain-routing rule: reject refuses before the tunnel goes up; direct
	// bypasses the pool and dials locally (still SSRF-filtered above); proxy
	// is the default pool-forwarding path. The rule is consulted on the host
	// part of the target so an IP-literal target falls through to proxy.
	action, _ := s.resolveRule(host)
	if route.Active && action == RuleActionDirect {
		action = RuleActionReject
	}
	switch action {
	case RuleActionReject:
		_, _ = client.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
		_ = client.Close()
		return
	case RuleActionDirect:
		s.handleConnectionDirect(ctx, httpTunnel(&drainConn{r: br, Conn: client}), target)
		return
	}
	// Select once before acknowledging; exhaustion cannot append a 503 to a 200.
	node, ok := s.selectConnectionNode(ctx, target, account)
	if !ok {
		if errors.Is(selectionErr, errDynamicSessionLimit) {
			_, _ = client.Write([]byte("HTTP/1.1 429 Too Many Requests\r\nContent-Length: 0\r\n\r\n"))
			_ = client.Close()
			return
		}
		s.writeExhaustedReply(client, "http", target)
		_ = client.Close()
		return
	}
	tunnel := httpTunnel(&drainConn{r: br, Conn: client})
	defer tunnel.Close()
	s.forwardConnection(ctx, tunnel, node, target, account)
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
	if _, buffered := client.(*drainConn); !buffered {
		client = &drainConn{Conn: client, r: bufio.NewReader(client)}
	}
	// Bound the inbound SOCKS5 handshake for the same reason as the HTTP path.
	_ = client.SetReadDeadline(time.Now().Add(inboundHandshakeTimeout))
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func(watchCtx context.Context, watchClient net.Conn) {
		select {
		case <-watchCtx.Done():
			_ = watchClient.Close()
		case <-stopWatch:
		}
	}(ctx, client)
	authCfg := s.snapshotConfig()
	var route dynamicRoute
	target, successReply, account, err := socks5HandshakeWithCredentials(client, authCfg.authForSocks(), func(username, password string) (string, bool) {
		name, ok := authCfg.checkAuth(password)
		if !ok {
			return "", false
		}
		var err error
		route, err = parseDynamicRoute(username, authCfg.DynamicRouting)
		return name, err == nil
	})
	ctx = context.WithValue(ctx, routeKey{}, route)
	if err != nil {
		_ = client.Close()
		return
	}
	ctx, releaseClient, policyErr := s.authorizeClient(ctx, account, target)
	if policyErr != nil {
		_ = writeSocksReply(client, 0x02)
		_ = client.Close()
		return
	}
	defer releaseClient()
	s.identifyConnection(ctx, account, target)
	_ = client.SetReadDeadline(time.Time{})
	host, _, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		host = target
	}
	if blocked, berr := s.checkTarget(ctx, host); blocked {
		code := byte(0x02)
		if berr != nil {
			s.logger.Warnf("entry: target resolution failed for %q: %v", target, berr)
			code = 0x04
		} else {
			s.logger.Warnf("entry: SSRF block %q (private/reserved target)", target)
		}
		_ = writeSocksReply(client, code)
		_ = client.Close()
		return
	}
	// Domain-routing rule: same actions as the HTTP path. SOCKS5 reply codes:
	//   reject -> 0x02 (connection not allowed by ruleset)
	//   direct -> local dial, then 0x00 success
	//   proxy  -> upstream setup, then 0x00 success
	action, _ := s.resolveRule(host)
	if route.Active && action == RuleActionDirect {
		action = RuleActionReject
	}
	switch action {
	case RuleActionReject:
		_ = writeSocksReply(client, 0x02) // connection not allowed
		_ = client.Close()
		return
	case RuleActionDirect:
		s.handleConnectionDirect(ctx, socksTunnel(client, successReply), target)
		return
	}
	node, ok := s.selectConnectionNode(ctx, target, account)
	if !ok {
		s.writeExhaustedReply(client, "socks", target)
		_ = client.Close()
		return
	}
	tunnel := socksTunnel(client, successReply)
	defer tunnel.Close()
	s.forwardConnection(ctx, tunnel, node, target, account)
}

func (s *Service) authForSocks() string {
	return s.snapshotConfig().authForSocks()
}

func (cfg Config) authForSocks() string {
	if cfg.AuthToken != "" || len(cfg.APIKeys) > 0 {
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
	return netguard.Dial(ctx, network, address, d.DialContext)
}

// ErrNoHealthy is returned when no healthy node is available.
var ErrNoHealthy = errors.New("no healthy node available")

// pipe bridges two connections bidirectionally with no cancellation context.
// It is the backwards-compatible wrapper around pipeContext used by tests; the
// production paths pass their connection context so a Stop / cancel tears the
// tunnel down instead of relying on the idle deadline.
func pipe(a, b net.Conn, idleTimeout time.Duration) (up, down uint64, err error) {
	return pipeContext(context.Background(), a, b, idleTimeout)
}

// pipeContext returns bytes written upstream and downstream after both copy loops stop.
// Traffic callbacks receive serialized deltas every 250 ms and a final flush before return.
func pipeContext(ctx context.Context, a, b net.Conn, idleTimeout time.Duration, traffic ...func(up, down uint64)) (up, down uint64, err error) {
	var wg sync.WaitGroup
	wg.Add(2)
	var upN, downN uint64
	var firstErr error
	var once sync.Once
	stop := func(err error) {
		once.Do(func() {
			firstErr = err
			_ = a.Close()
			_ = b.Close()
		})
	}
	var throttling atomic.Int32
	refreshIdle := func() {
		if throttling.Load() > 0 {
			_ = a.SetReadDeadline(time.Time{})
			_ = b.SetReadDeadline(time.Time{})
			return
		}
		deadline := time.Now().Add(idleTimeout)
		_ = a.SetReadDeadline(deadline)
		_ = b.SetReadDeadline(deadline)
	}
	refreshIdle()
	doneCh := make(chan struct{})
	monitorDone := make(chan struct{})
	var cancelled <-chan struct{}
	if ctx != nil {
		cancelled = ctx.Done()
	}
	go func() {
		defer close(monitorDone)
		var ticks <-chan time.Time
		var uploaded, downloaded uint64
		report := func() {}
		if len(traffic) > 0 && traffic[0] != nil {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			ticks = ticker.C
			report = func() {
				up, down := atomic.LoadUint64(&upN), atomic.LoadUint64(&downN)
				if up != uploaded || down != downloaded {
					traffic[0](up-uploaded, down-downloaded)
					uploaded, downloaded = up, down
				}
			}
		}
		for {
			select {
			case <-cancelled:
				stop(nil)
				cancelled = nil
			case <-ticks:
				report()
			case <-doneCh:
				report()
				return
			}
		}
	}()

	// Either direction keeps the tunnel active; a clean EOF only closes its write half.
	copyTo := func(dst net.Conn, src net.Conn, counter *uint64, upload bool) {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				offset := 0
				for offset < n {
					allowed := n - offset
					control, _ := ctx.Value(trafficControlKey{}).(*clientTraffic)
					if control != nil {
						throttling.Add(1)
						_ = a.SetReadDeadline(time.Time{})
						_ = b.SetReadDeadline(time.Time{})
						var policyErr error
						allowed, policyErr = control.take(ctx, allowed, upload)
						throttling.Add(-1)
						if policyErr != nil {
							stop(nil)
							return
						}
					}
					refreshIdle()
					_ = dst.SetWriteDeadline(time.Now().Add(idleTimeout))
					written, werr := dst.Write(buf[offset : offset+allowed])
					if control != nil {
						control.record(allowed, written, upload)
					}
					atomic.AddUint64(counter, uint64(written))
					if written != allowed && werr == nil {
						werr = io.ErrShortWrite
					}
					if werr != nil {
						stop(werr)
						return
					}
					offset += written
					refreshIdle()
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					if writer, ok := dst.(closeWriter); ok {
						if err := writer.CloseWrite(); err != nil {
							stop(err)
						}
					}
				} else if errors.Is(rerr, os.ErrDeadlineExceeded) {
					stop(nil)
				} else {
					stop(rerr)
				}
				return
			}
		}
	}
	go copyTo(b, a, &upN, true)
	go copyTo(a, b, &downN, false)
	wg.Wait()
	close(doneCh)
	<-monitorDone
	// A cancel-driven close surfaces as a read error on both conns; that is a
	// shutdown, not a node failure, so do not attribute it to the upstream.
	if ctx != nil && ctx.Err() != nil {
		firstErr = nil
	}
	// Clear deadlines so a reused conn (tests) doesn't inherit them.
	_ = a.SetReadDeadline(time.Time{})
	_ = b.SetReadDeadline(time.Time{})
	_ = a.SetWriteDeadline(time.Time{})
	_ = b.SetWriteDeadline(time.Time{})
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

	// connPollInterval is how often connWrapper re-checks the stop channel while
	// a Read is blocked, bounding how long Stop waits for a handshake read to
	// notice cancellation.
	connPollInterval = 100 * time.Millisecond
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

func (s *Service) recordNodeFailure(node model.Proxy, err error) {
	if errors.Is(err, ErrClientPolicy) || proxydial.IsTargetRejection(err) || errors.Is(err, context.Canceled) || errors.Is(err, proxydial.ErrEngineUnavailable) {
		return
	}
	streak := s.recorder.RecordFailure(node.ID)
	cfg := s.snapshotConfig()
	if !cfg.AutoBlacklist || cfg.UnhealthyThreshold <= 0 || streak < int64(cfg.UnhealthyThreshold) {
		return
	}
	if s.blacklist != nil {
		if saveErr := s.blacklist.Blacklist(node.ID, err.Error()); saveErr != nil {
			s.logger.Warnf("entry: blacklist %s: %v", node.ID, saveErr)
			return
		}
	}
	if streak == int64(cfg.UnhealthyThreshold) {
		msg := fmt.Sprintf("node %s quarantined after %d failures: %v", node.ID, streak, err)
		s.logger.Warnf("entry: %s", msg)
		if s.bus != nil {
			s.bus.Publish(eventbus.NodeEvent(node.ID, node.Name, string(model.StatusBlacklisted), msg))
		}
	}
}

func (s *Service) ActiveNodeConnections(id string) int {
	s.activeNodesMu.Lock()
	n := s.activeNodes[id]
	s.activeNodesMu.Unlock()
	for _, child := range s.profiles {
		n += child.ActiveNodeConnections(id)
	}
	return n
}
func (s *Service) changeActiveNode(id string, delta int) {
	s.activeNodesMu.Lock()
	defer s.activeNodesMu.Unlock()
	if s.activeNodes == nil {
		s.activeNodes = map[string]int{}
	}
	s.activeNodes[id] += delta
	if s.activeNodes[id] <= 0 {
		delete(s.activeNodes, id)
	}
}

func (s *Service) closeChangedClients(old, updated []APIKey) {
	changed := map[string]bool{}
	for _, before := range old {
		found := false
		for _, after := range updated {
			if before.ID == after.ID && before.ID != "" || before.ID == "" && before.Name == after.Name {
				found = true
				if !reflect.DeepEqual(before.Policy, after.Policy) {
					changed[before.ID] = true
				}
				break
			}
		}
		if !found {
			changed[before.ID] = true
		}
	}
	if len(changed) == 0 {
		return
	}
	for _, connection := range s.Connections("") {
		if changed[connection.ClientID] {
			s.CloseConnection(connection.ID)
		}
	}
}
