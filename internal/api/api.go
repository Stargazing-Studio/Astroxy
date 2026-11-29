// Package api implements the HTTP REST + WebSocket API for the proxy pool
// (API_CONTRACT.md v2) using chi v5 routing and the coder/websocket library.
//
// Endpoints are mounted under /api. The SPA is served at / via the embedded
// filesystem with an index.html fallback. A bearer-token (or session-cookie)
// auth middleware protects every /api/* route except /api/auth/*, /api/sub*,
// /api/health and /api/version.
//
// All dependencies (store, scheduler, entry, metrics, eventbus, logbuf,
// importer, clash) are injected so tests exercise every endpoint with stubs.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/Stargazing-Studio/Astroxy/internal/alerts"
	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/nodelock"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// Scheduler is the subset of the scheduler the API needs. The real scheduler
// satisfies it; tests inject a stub.
type Scheduler interface {
	TriggerCheck(ctx context.Context) (string, error)
	RefreshSource(ctx context.Context, id string) (string, error)
	RefreshAll(ctx context.Context) (string, error)
	// TriggerFetch waits for all enabled sources, independently of their deadlines.
	TriggerFetch(ctx context.Context) error
	Subscribe() chan scheduler.Event
	Unsubscribe(ch chan scheduler.Event)
}

// Entry is the subset of the entry service the API needs. The health endpoint
// only reads Disabled/Active; the per-client key management endpoints use
// UpdateAPIKeys + UpdateRules (already part of the concrete *entry.Service and
// surfaced here via KeyManager for a narrow interface).
type Entry interface {
	Disabled() bool
	Active() (http, socks bool)
}

// KeyManager applies live key changes and authenticates distribution clients.
type KeyManager interface {
	UpdateAPIKeys(keys []entry.APIKey)
	UpdateRules(rules []entry.RuleConfig)
	// ValidateAPIKey checks whether the given key matches any configured
	// per-client API key (constant-time compare). Returns the matched key's
	// name and true on success. Used by the auth middleware to authenticate
	// distributor clients presenting an X-API-Key header.
	ValidateAPIKey(presented string) (matchedName string, ok bool)
}

// SourceRebuilder is the subset of *source.Manager the Sources CRUD handlers
// use to live-reload the in-memory source set after a create/update/delete.
// Defining it as a local interface (rather than importing *source.Manager
// directly) keeps the test stub trivial — a fake can record the calls without
// building real source adapters. The concrete *source.Manager satisfies it.
type SourceRebuilder interface {
	// Rebuild reconstructs the enabled source set from cfg using fetch as the
	// HTTP backend. On error the live set is left untouched so a bad config
	// entry cannot wipe the currently-serving sources.
	Rebuild(cfg *config.Config, fetch source.Fetcher) error
}

// Server is the HTTP API server.
type Server struct {
	onRestored      func()
	engine          proxydial.OutboundEngine
	playgroundSlots chan struct{}
	alertMonitor    *alerts.Monitor
	store           store.Store
	sched           Scheduler
	clashOpts       clash.Options
	cfg             *config.Config
	cfgPath         string
	cfgMu           sync.RWMutex
	onSave          func(*config.Config) error
	startupConfig   config.Config
	configApplyMu   sync.Mutex
	restartPending  bool
	importBatches   importBatchCache

	auth *auth.Authenticator
	// subToken gates the public /api/sub endpoints. Guarded by subTokenMu so a
	// runtime SetSubToken (config hot-reload of auth.sub_token) is race-free
	// against the sub handlers reading it.
	subTokenMu         sync.RWMutex
	subToken           string             // when set, /api/sub requires ?token= matching this
	ssrfCheck          func(string) error // override for tests; nil → entry.IsBlockedURL
	subscriptionClient *http.Client
	bus                *eventbus.Bus
	logs               *logbuf.Buffer
	metrics            *metrics.Metrics
	entry              Entry
	keyManager         KeyManager // optional; when nil, /api/entry/keys returns 503
	checker            *checker.Checker
	events             *eventRing
	clock              func() time.Time
	wsAuthInterval     time.Duration

	// Exclusive for membership/role changes and restore; shared for per-user operations.
	userManageMu sync.RWMutex
	userLocks    sync.Map

	// sourceMgr live-reloads the in-memory source set after a Sources CRUD
	// operation so the scheduler's next FetchAll sees the change without a
	// restart. Optional; when nil (tests) CRUD still persists the record.
	sourceMgr   SourceRebuilder
	sourceFetch source.Fetcher // shared HTTP backend for Rebuild; nil → no rebuild

	// draining is set true during graceful shutdown so /api/health reports
	// ready=false and an external load balancer can route traffic away
	// before the process stops. Toggled via SetDraining / POST /api/drain.
	draining atomic.Bool
	// nodeWriteGuard serializes this server's node read-modify-write sequences
	// (persistProbe) against the scheduler's (persistCheckedBatch, saveFetched).
	// The two live in different packages, so without a shared lock a scheduler
	// writeback landing between persistProbe's Get and Save (or vice versa) was
	// clobbered and reverted Raw/Transport/Name/credentials to the reader's
	// pre-read snapshot. main constructs ONE nodelock.Guard and injects it here
	// (WithNodeWriteGuard) and into the scheduler; when unwired, New allocates a
	// private guard so probes still serialize against each other.
	nodeWriteGuard *nodelock.Guard

	// distributeLimiter rate-limits the /distribute read surface per client
	// IP (token bucket). nil or rate<=0 disables limiting. Wired in main
	// from api.distribute_rate / api.distribute_burst; injectable via
	// WithDistributeLimiter for tests.
	distributeLimiter *ipLimiter
}

func WithEngine(engine proxydial.OutboundEngine) Option { return func(s *Server) { s.engine = engine } }
func WithRestoreCallback(fn func()) Option              { return func(s *Server) { s.onRestored = fn } }

// Option configures a Server.
type Option func(*Server)

// WithClashOptions sets defaults for the generated Clash subscription.
func WithClashOptions(o clash.Options) Option { return func(s *Server) { s.clashOpts = o } }

// WithAuth sets the session authenticator (required for protected routes).
func WithAuth(a *auth.Authenticator) Option { return func(s *Server) { s.auth = a } }

// WithSubToken gates /api/sub (and /api/sub/merge) behind a ?token= query (or
// X-Sub-Token header) that must match. As of the fail-closed change, /api/sub
// and /api/sub/merge REFUSE requests when subToken is unset, so an operator who
// wants the public/anonymous subscription behavior must explicitly set a token
// and distribute it (or a subscription URL embedding it). This stops an
// unconfigured deployment from leaking the full node pool to anyone who can
// reach the API.
func WithSubToken(t string) Option { return func(s *Server) { s.subToken = t } }

// subTokenValue returns the live subscription token under the read lock.
func (s *Server) subTokenValue() string {
	s.subTokenMu.RLock()
	defer s.subTokenMu.RUnlock()
	return s.subToken
}

// SetSubToken updates the live subscription token so a PUT /api/config that
// changes auth.sub_token takes effect without a process restart. main calls it
// from the config-save hook. Never logs the value.
func (s *Server) SetSubToken(t string) {
	s.subTokenMu.Lock()
	s.subToken = t
	s.subTokenMu.Unlock()
}

// WithSSRFCheck overrides the SSRF guard used by /api/sub/merge. Production
// callers must NOT set it — the default (entry.IsBlockedURL) is the strict
// guard that rejects loopback, RFC 1918, CGNAT, link-local incl. cloud metadata,
// ULA, and non-http(s) schemes. Tests set it to a no-op (or a guard that
// allows loopback) so the fetch+parse+merge+dedup pipeline can be exercised
// against an httptest.Server, which by definition binds to 127.0.0.1.
func WithSSRFCheck(f func(string) error) Option { return func(s *Server) { s.ssrfCheck = f } }

// WithEventBus sets the event bus streamed over /api/ws.
func WithEventBus(b *eventbus.Bus) Option { return func(s *Server) { s.bus = b } }

// WithLogBuffer sets the log ring buffer for /api/logs.
func WithLogBuffer(b *logbuf.Buffer) Option { return func(s *Server) { s.logs = b } }

// WithMetrics sets the metrics store for /api/stats + /api/traffic.
func WithMetrics(m *metrics.Metrics) Option { return func(s *Server) { s.metrics = m } }

// WithEntry sets the entry listener service for /api/health status.
func WithEntry(e Entry) Option { return func(s *Server) { s.entry = e } }

// WithKeyManager wires the entry-side hot-swap surface used by the
// /api/entry/keys endpoints. The concrete *entry.Service implements both Entry
// and KeyManager; pass the same pointer to WithEntry + WithKeyManager. When not
// set (or set to nil), the key-management endpoints return 503.
func WithKeyManager(km KeyManager) Option { return func(s *Server) { s.keyManager = km } }

// WithChecker sets the proxy checker used by /api/nodes/:id/probe and the bulk
// probe action to run live single-node / multi-node probes on demand.
func WithChecker(c *checker.Checker) Option { return func(s *Server) { s.checker = c } }

// WithNodeWriteGuard injects the process-wide node read-modify-write guard that
// makes persistProbe mutually exclusive with the scheduler's saveFetched and
// persistCheckedBatch. main constructs one nodelock.Guard and passes the same
// instance to both, closing the cross-package clobber where a scheduler write
// landing inside a probe's Get→Save window was reverted. A nil guard is ignored
// (the private default allocated by New stays in place), so unwired callers and
// tests are unaffected.
func WithNodeWriteGuard(g *nodelock.Guard) Option {
	return func(s *Server) {
		if g != nil {
			s.nodeWriteGuard = g
		}
	}
}

// WithSourceManager wires the live source manager the Sources CRUD handlers
// rebuild after a create/update/delete. When set, an API edit to a source is
// reflected in the scheduler's next FetchAll without a process restart — the
// manager and the scheduler share the same *source.Manager instance. Optional;
// when nil, CRUD still persists the record but the in-memory set only refreshes
// on next startup.
func WithSourceManager(m SourceRebuilder) Option { return func(s *Server) { s.sourceMgr = m } }

// WithSourceFetcher sets the shared HTTP backend passed to the source manager's
// Rebuild after a Sources CRUD operation. It must be the same *source.HTTPFetcher
// main constructs and passes to the manager so the rebuilt sources use the same
// User-Agent / client as the originals. Optional; when nil, Rebuild is skipped
// even if a manager is wired (the CRUD still persists).
func WithSourceFetcher(f source.Fetcher) Option { return func(s *Server) { s.sourceFetch = f } }

// WithConfigSaveHook registers a callback invoked after a successful config
// PUT. It lets main apply the new config to the running app.
func WithConfigSaveHook(f func(*config.Config) error) Option {
	return func(s *Server) { s.onSave = f }
}

// WithClock injects a clock for tests.
func WithClock(f func() time.Time) Option { return func(s *Server) { s.clock = f } }

// WithDistributeLimiter injects the per-IP rate limiter that protects the
// /distribute read surface. A nil limiter or one with rate<=0 disables
// limiting. main constructs this from api.distribute_rate /
// api.distribute_burst; tests inject a tuned limiter.
func WithDistributeLimiter(l *ipLimiter) Option {
	return func(s *Server) { s.distributeLimiter = l }
}

// WithDistributeRateLimit constructs and injects the per-IP rate limiter from
// a rate/burst pair, the shape main.go has from config. It is the exported
// counterpart to WithDistributeLimiter: the ipLimiter type is unexported, so
// main cannot build one directly and passes the scalar config values here
// instead. A rate <= 0 produces a disabled limiter (passes through).
func WithDistributeRateLimit(rate float64, burst int) Option {
	return func(s *Server) { s.distributeLimiter = newIPLimiter(rate, burst, time.Now) }
}

// StartDistributeSweeper launches the background pruner for the distribute
// rate limiter. It stops when the stop channel closes (main passes
// ctx.Done()). A no-op when no limiter is configured or the limiter is
// disabled, so calling it unconditionally from main is safe.
func (s *Server) StartDistributeSweeper(stop <-chan struct{}, sweepInterval time.Duration) {
	if s.distributeLimiter == nil {
		return
	}
	s.distributeLimiter.startSweeper(stop, sweepInterval)
}

// SetDraining toggles the draining flag. When true, /api/health reports
// ready=false so external load balancers stop sending traffic before the
// process shuts down. main calls SetDraining(true) the moment shutdown
// begins, before stopping the entry listener.
func (s *Server) SetDraining(d bool) { s.draining.Store(d) }

// Version / build identifiers overridable via -ldflags.
var (
	version   = "0.2.0-dev"
	build     = "dev"
	goVersion = ""
	startTime = time.Now()
)

// New constructs a Server. cfgPath is where PUT /api/config persists.
func New(st store.Store, sched Scheduler, cfg *config.Config, cfgPath string, opts ...Option) *Server {
	s := &Server{
		playgroundSlots: make(chan struct{}, 4),
		store:           st,
		sched:           sched,
		cfg:             cfg,
		cfgPath:         cfgPath,
		clock:           time.Now,
		nodeWriteGuard:  nodelock.New(),
	}
	for _, o := range opts {
		o(s)
	}
	s.startupConfig = *s.cfg
	policy, _ := netguard.New(s.cfg.Outbound.FetchAllowedCIDRs)
	s.alertMonitor = alerts.New(policy)
	s.alertMonitor.Configure(s.cfg.Alerts)
	s.startupConfig.Entry.Profiles = config.CloneListenerProfiles(s.cfg.Entry.Profiles)
	if s.logs == nil {
		s.logs = logbuf.New(logbuf.DefaultCapacity)
	}
	if s.events == nil {
		// EventRingCapacity bounds the /api/events ring; default 200 via config
		// ApplyDefaults. A non-positive value is handled by newEventRing, which
		// falls back to the same default, so a missing/zero field is safe.
		s.cfgMu.RLock()
		cap := s.cfg.API.EventRingCapacity
		s.cfgMu.RUnlock()
		s.events = newEventRing(cap)
	}
	if s.bus != nil {
		s.events.subscribe(s.bus)
	}
	return s
}

// Router builds the chi router with all middleware and the /api routes. The
// SPA fallback is mounted by the caller (main) via SPAHandler.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	s.mountAPI(r)
	return r
}

// APIRouter returns the chi router exposing the /api routes only.
func (s *Server) APIRouter() http.Handler { return s.Router() }

// mountAPI wires middleware and the /api routes onto r.
func (s *Server) mountAPI(r chi.Router) {
	r.Use(middleware.RequestID)
	// NOTE: middleware.RealIP is intentionally NOT used. It blindly trusts the
	// X-Forwarded-For header, which allows an attacker to forge arbitrary client
	// IPs and bypass the per-IP login rate limiter (each request gets a fresh
	// fake IP). Instead, ClientIPFromRequest reads the raw TCP RemoteAddr that
	// only the kernel can set, making the rate-limit key unspoofable from the
	// application layer.
	r.Use(s.requestLogger)
	r.Use(middleware.Recoverer)
	r.Use(s.corsMiddleware())

	r.Route("/api", func(r chi.Router) {
		// Public routes (no auth).
		r.Post("/auth/login", s.handleLogin)
		// Two-step 2FA login: after a password-only login returns
		// {requires_2fa: true, challenge_token}, the client submits the
		// TOTP/backup code here to exchange the challenge for a real session
		// token. Public because the caller has not yet authenticated.
		r.Post("/auth/login/2fa", s.handleLogin2FA)
		r.Get("/health", s.handleHealth)
		r.Get("/version", s.handleVersion)
		r.Post("/probe-worker/{id}/heartbeat", s.handleProbeHeartbeat)
		r.Post("/probe-worker/{id}/settings", s.handleProbeSettings)
		r.Post("/probe-worker/{id}/claim", s.handleProbeClaim)
		r.Post("/probe-worker/{id}/report", s.handleProbeReport)
		// /metrics is public (like /health) so Prometheus scrapers with no
		// session token can poll it. The exposition is read-only and carries
		// no sensitive data (counts + durations only). It is registered only
		// when enable_metrics is true; when disabled the route is absent and
		// returns 404, matching the fact that main does not construct the
		// metrics store either (DEEP_REVIEW R19).
		if s.cfg.EnableMetrics {
			r.Get("/metrics", s.handleMetrics)
		}
		// Subscription endpoints are public (Clash clients have no session).
		r.Get("/entry-sub", s.handleEntrySubscription)
		r.Get("/sub", s.handleSub)
		r.Get("/sub/g/{id}", s.handleGrantSubscription)
		r.Get("/sub/pac", s.handlePAC)
		r.Get("/sub/meta", s.handleSubMeta)
		r.Get("/sub/merge", s.handleSubMerge)

		// Everything else requires auth.
		r.Group(func(r chi.Router) {
			r.Use(s.authMiddleware)
			r.Use(s.auditMiddleware)
			r.Post("/auth/logout", s.handleLogout)
			r.Get("/auth/session", s.handleSession)

			r.Get("/stats", s.handleStats)
			r.Get("/assets/due", s.handleDueAssets)
			r.Get("/alerts", s.handleAlertStatus)
			r.Get("/probes", s.handleProbes)
			r.Get("/probes/matrix", s.handleProbeMatrix)
			r.Post("/probes", s.handleProbeCreate)
			r.Put("/probes/{id}", s.handleProbeUpdate)
			r.Delete("/probes/{id}", s.handleProbeDelete)
			r.Post("/probes/{id}/token", s.handleProbeRotate)
			r.Post("/probes/{id}/check", s.handleProbeStart)
			r.Post("/probes/{id}/cancel", s.handleProbeCancel)
			r.Get("/probes/{id}/results", s.handleProbeResults)

			r.Get("/nodes/cleanup-status", s.handleCleanupStatus)
			r.Get("/nodes", s.handleNodesList)
			r.Post("/nodes", s.handleNodeCreate)
			r.Get("/nodes/regions", s.handleNodesRegions)
			r.Get("/nodes/aggregate", s.handleNodeAggregation)
			r.Get("/nodes/export", s.handleNodesExport)
			r.Post("/nodes/bulk", s.handleNodesBulk)
			r.Get("/nodes/{id}", s.handleNodeGet)
			r.Put("/nodes/{id}", s.handleNodeUpdate)
			r.Delete("/nodes/{id}", s.handleNodeDelete)
			r.Post("/nodes/{id}/probe", s.handleNodeProbe)
			r.Post("/nodes/{id}/request", s.handlePlayground)
			r.Post("/nodes/{id}/blacklist", s.handleNodeBlacklist)
			r.Post("/nodes/{id}/enable", s.handleNodeEnable)
			r.Post("/nodes/{id}/disable", s.handleNodeDisable)

			r.Get("/sources", s.handleSourcesList)
			r.Get("/sources/catalog", s.handleSourceCatalog)
			r.Post("/sources", s.handleSourceCreate)
			r.Put("/sources/{id}", s.handleSourceUpdate)
			r.Delete("/sources/{id}", s.handleSourceDelete)
			r.Post("/sources/{id}/refresh", s.handleSourceRefresh)
			r.Post("/sources/refresh-all", s.handleSourceRefreshAll)

			r.Post("/import/parse", s.handleImportParse)
			r.Post("/import", s.handleImport)

			r.Post("/check", s.handleCheck)
			r.Get("/check/active", s.handleCheckActive)

			r.Get("/events", s.handleEvents)
			r.Get("/logs", s.handleLogs)
			r.Get("/traffic", s.handleTraffic)
			r.Get("/connections", s.handleConnections)
			r.Get("/client/receipts", s.handleClientReceipts)
			r.Get("/sessions", s.handleSessions)
			r.Post("/sessions/{id}/rotate", s.handleSessionRotate)
			r.Post("/feedback", s.handleFeedback)
			r.Get("/entry/clients", s.handleClients)
			r.Get("/entry/clients/{id}/usage", s.handleClientUsage)
			r.Post("/entry/clients", s.handleClientCreate)
			r.Put("/entry/clients/{id}", s.handleClientUpdate)
			r.Post("/entry/clients/{id}/rotate-key", s.handleClientKeyRotate)
			r.Post("/route/dry-run", s.handleRouteDryRun)
			r.Delete("/connections/{id}", s.handleConnectionClose)
			r.Post("/connections/close", s.handleConnectionsClose)

			r.Get("/diagnostics/problematic", s.handleDiagProblematic)
			r.Get("/diagnostics/top-traffic", s.handleDiagTopTraffic)
			r.Get("/diagnostics/error-distribution", s.handleDiagErrorDist)
			r.Get("/diagnostics/check-coverage", s.handleCheckCoverage)
			r.Get("/diagnostics/latency-distribution", s.handleDiagLatencyDist)
			r.Post("/diagnostics/reconnect", s.handleDiagReconnect)

			r.Get("/config", s.handleGetConfig)
			r.Put("/config", s.handlePutConfig)
			r.Post("/config/reload", s.handleConfigReload)
			// Config import/export. Registered as separate leaf routes (not under
			// /config/{id}) and before any catch-all; rbacAllowed gates both to
			// admin, and the export GET is audited via sensitiveReadPrefixes.
			r.Get("/config/export", s.handleConfigExport)
			r.Post("/config/import", s.handleConfigImport)

			r.Get("/groups", s.handleGroups)
			r.Get("/selections", s.handleSelections)
			r.Post("/selections", s.handleSelectionSave)
			r.Post("/selections/preview", s.handleSelectionPreview)
			r.Put("/selections/{id}", s.handleSelectionSave)
			r.Delete("/selections/{id}", s.handleSelectionDelete)

			// Operator controls for fetch + drain. POST /api/fetch triggers an
			// immediate aggregate fetch across all sources (same path the
			// fetchLoop runs on schedule); per-source granularity stays at
			// /api/sources/{id}/refresh. POST /api/drain toggles the draining
			// flag so /api/health reports ready=false and a load balancer can
			// route traffic away before the process stops.
			r.Post("/fetch", s.handleFetch)
			r.Post("/drain", s.handleDrain)

			// Node distribution API (distributor mode core). Protected by
			// authMiddleware like every other route in this group; in addition
			// the X-API-Key header is accepted (see authMiddleware) so
			// distributor clients with a per-client entry key can authenticate
			// without a session token.
			//
			// All three /distribute surfaces are rate-limited per IP via a
			// token bucket. The reads (/distribute, /distribute/stats) are the
			// paths most exposed to abusive polling (a client scraping nodes
			// in a tight loop). /distribute/refresh is an operator-only
			// mutation, but it triggers a full source re-fetch which is
			// expensive on the backend, so an unthrottled loop could be used
			// to amplify load; wrapping it in the same limiter bounds that
			// abuse without affecting a normal operator cadence.
			r.With(s.rateLimitMiddleware(s.distributeLimiter)).Get("/distribute", s.handleDistribute)
			r.With(s.rateLimitMiddleware(s.distributeLimiter)).Get("/distribute/stats", s.handleDistributeStats)
			r.With(s.rateLimitMiddleware(s.distributeLimiter)).Post("/distribute/refresh", s.handleDistributeRefresh)

			// Per-client entry API keys (CRUD). The handlers mutate s.cfg.Entry.APIKeys
			// under cfgMu, persist via the same YAML path used by PUT /config, then
			// hot-swap the live key set via the KeyManager hook so new connections
			// see the change without a listener restart.
			r.Get("/entry/keys", s.handleEntryKeysList)
			r.Get("/subscription-grants", s.handleGrants)
			r.Post("/subscription-grants", s.handleGrantCreate)
			r.Post("/subscription-grants/{id}/rotate", s.handleGrantRotate)
			r.Delete("/subscription-grants/{id}", s.handleGrantRevoke)
			r.Get("/subscription-grants/{id}/audit", s.handleGrantAudit)
			r.Post("/entry/keys", s.handleEntryKeyCreate)
			r.Delete("/entry/keys/{name}", s.handleEntryKeyDelete)

			// User management (RBAC). rbacAllowed gates the entire /api/users*
			// surface to admin for both reads and mutations, so these handlers
			// need not re-check the role; self-protection and last-admin guards
			// live in users.go as data-integrity checks.
			r.Get("/users", s.handleUsersList)
			r.Post("/users", s.handleUserCreate)
			r.Get("/users/{id}", s.handleUserGet)
			r.Put("/users/{id}", s.handleUserUpdate)
			r.Delete("/users/{id}", s.handleUserDelete)
			r.Post("/users/{id}/change-password", s.handleChangePassword)
			r.Post("/users/{id}/enable-2fa", s.handleEnable2FA)
			r.Post("/users/{id}/disable-2fa", s.handleDisable2FA)

			// Backup/restore. rbacAllowed gates both /api/backup and
			// /api/restore to admin (the backup download streams the whole
			// database, and restore rewrites it in place). The GET download is
			// audited via sensitiveReadPrefixes ("/api/backup"); the POST
			// restore is a mutation so auditMiddleware records it
			// unconditionally, and handleRestore also appends an explicit
			// audit line.
			r.Post("/backup", s.handleBackup)
			r.Post("/restore", s.handleRestore)

			r.Get("/ws", s.handleWS)
		})
	})
}

// corsMiddleware builds a CORS handler from the configured allowlist. When
// api.cors_origins is non-empty, only those origins receive reflected
// Access-Control-Allow-Origin + Allow-Credentials: true (the safe form that
// permits cookie/session credentialed requests from a known set of origins).
// When the allowlist is empty we degrade to a wildcard policy with
// AllowCredentials: false — permissive, but never credentialed, which avoids
// the dangerous "*" + credentials combination that enabled CSRF.
//
// The WS Origin check (handleWS) reads the same allowlist via
// originAllowedBy so the WS upgrade decision is consistent with the REST
// CORS policy.
func (s *Server) corsMiddleware() func(http.Handler) http.Handler {
	s.cfgMu.RLock()
	origins := append([]string(nil), s.cfg.API.CORSOrigins...)
	s.cfgMu.RUnlock()

	if len(origins) == 0 {
		// Backward-compat: no allowlist configured. Permit any origin but never
		// echo credentials. Browsers will still send simple cross-origin
		// requests; they simply cannot carry the session cookie, so a
		// logged-in operator's session cannot be driven from a third-party
		// site.
		return cors.Handler(cors.Options{
			AllowedOrigins:   []string{"*"},
			AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
			AllowedHeaders:   []string{"*"},
			AllowCredentials: false,
			MaxAge:           300,
		})
	}
	// Normalize for case-insensitive matching against the request Origin.
	normalized := make([]string, 0, len(origins))
	for _, o := range origins {
		normalized = append(normalized, strings.ToLower(strings.TrimSpace(o)))
	}
	return cors.Handler(cors.Options{
		AllowedOrigins:   normalized,
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"*"},
		AllowCredentials: true, // safe: origins is a finite allowlist, never "*"
		MaxAge:           300,
	})
}

// requestLogger logs requests, skipping the noisy WS path.
func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if !strings.HasPrefix(r.URL.Path, "/api/ws") {
			fmt.Printf("%s %s %d %s\n", r.Method, r.URL.Path, ww.Status(), time.Since(start))
		}
	})
}

// --- auth middleware -------------------------------------------------------

// ctxKey is an unexported context key type used to carry audit attribution
// (the authenticated principal and client IP) from authMiddleware into
// auditMiddleware so mutating operations get a log line recording who did
// what from where.
type ctxKey string

const (
	// ctxActor is the audit principal: "admin"/"<username>" for session/bearer
	// auth, "key:<name>" for X-API-Key, "anonymous" for dev mode. Kept for the
	// audit trail so existing entries keep their historical actor label.
	ctxActor ctxKey = "actor"
	// ctxActorIP is the client IP captured for audit attribution.
	ctxActorIP ctxKey = "actorIP"
	// ctxUser is the authenticated username for a session/bearer token. Empty
	// for API-key and dev-mode (anonymous) callers; used by the RBAC handlers
	// to attribute user-management mutations.
	ctxUser ctxKey = "user"
	// Session roles are resolved from the current account before dispatch.
	ctxRole    ctxKey = "role"
	ctxSession ctxKey = "session"
)

// actorFromContext returns the principal string stored by authMiddleware,
// or "anonymous" when the context carries none (e.g. no authenticator in dev
// mode, or a public route that did not pass through authMiddleware).
func actorFromContext(ctx context.Context) string {
	if a, ok := ctx.Value(ctxActor).(string); ok && a != "" {
		return a
	}
	return "anonymous"
}

// userFromContext returns the authenticated username stored by authMiddleware,
// or "" when the caller authenticated via an API key or dev mode (neither
// carries a username). Used by user-management handlers to attribute and
// self-target operations (e.g. preventing a user from disabling themselves).
func userFromContext(ctx context.Context) string {
	if u, ok := ctx.Value(ctxUser).(string); ok {
		return u
	}
	return ""
}

// roleFromContext returns the authenticated role stored by authMiddleware as
// a store.Role, defaulting to store.RoleAdmin when none is present. The
// admin default preserves the legacy password-only path (which authenticates
// as the bootstrap admin) and dev mode, so neither is accidentally locked out
// by the RBAC layer.
func roleFromContext(ctx context.Context) store.Role {
	if r, ok := ctx.Value(ctxRole).(string); ok && r != "" {
		if store.ValidRole(store.Role(r)) {
			return store.Role(r)
		}
	}
	return store.RoleAdmin
}

// ipFromContext returns the client IP stored by authMiddleware, or the raw
// RemoteAddr when the context carries none.
func ipFromContext(ctx context.Context, r *http.Request) string {
	if ip, ok := ctx.Value(ctxActorIP).(string); ok && ip != "" {
		return ip
	}
	return auth.ClientIPFromRequest(r)
}

// authMiddleware validates the bearer token, session cookie, ?token= query, or
// X-API-Key header on every protected route. When no authenticator is configured
// (dev), all requests pass. The token may be supplied via the Authorization:
// Bearer header, the session cookie, or (for WebSocket, which cannot set custom
// headers in the browser) a ?token= query parameter. Additionally, the X-API-Key
// header is accepted when it matches any per-client entry API key (via the
// KeyManager); this lets distributor clients authenticate with a per-client key
// instead of a session token.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// X-API-Key: when the KeyManager is wired and the header matches a
		// configured per-client entry key, the request is authenticated. This
		// runs before the session/bearer check so a distributor client with no
		// session token can still reach the protected /api/distribute endpoints.
		// C1: an API key is a distributor-only credential — it must NOT unlock
		// the console's admin surface (/api/config, /api/entry/keys, /api/users,
		// …). Restrict it to the /api/distribute* read paths; anything else is a
		// 403 so a leaked distribution key cannot pivot into admin actions.
		if key := r.Header.Get("X-API-Key"); key != "" && (businessKeyPath(r.Method, r.URL.Path) || r.URL.Query().Get("profile") != "" && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/distribute")) {
			service, ok := s.entry.(businessEntry)
			if !ok {
				writeError(w, 503, errors.New("entry service is unavailable"))
				return
			}
			_, name, valid := service.ClientIdentity(key, r.URL.Query().Get("profile"))
			if !valid {
				writeError(w, 401, errors.New("invalid client key for this listener"))
				return
			}
			ctx := context.WithValue(r.Context(), ctxActor, "key:"+name)
			ctx = context.WithValue(ctx, ctxActorIP, auth.ClientIPFromRequest(r))
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if apiKey := r.Header.Get("X-API-Key"); apiKey != "" && s.keyManager != nil {
			if name, ok := s.keyManager.ValidateAPIKey(apiKey); ok {
				if !strings.HasPrefix(r.URL.Path, "/api/distribute") {
					writeError(w, http.StatusForbidden, errors.New("API key is restricted to /api/distribute*"))
					return
				}
				ctx := context.WithValue(r.Context(), ctxActor, "key:"+name)
				ctx = context.WithValue(ctx, ctxActorIP, auth.ClientIPFromRequest(r))
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
		}
		info, err := s.resolveSession(r)
		if err != nil {
			status := http.StatusUnauthorized
			if errors.Is(err, errAccountDisabled) || errors.Is(err, errAccountRole) {
				status = http.StatusForbidden
			} else if errors.Is(err, errAccountUnavailable) || errors.Is(err, auth.ErrSessionUnavailable) {
				status = http.StatusServiceUnavailable
			}
			if s.logs != nil && status == http.StatusForbidden {
				s.logs.AppendWith("audit", fmt.Sprintf("%s %s -> 403 (%s)", r.Method, r.URL.Path, err),
					info.Username, auth.ClientIPFromRequest(r), s.nowT())
			}
			writeError(w, status, err)
			return
		}
		role, actor := info.Role, info.Username
		if s.auth == nil {
			actor = "anonymous"
		}
		if !rbacAllowed(role, r.Method, r.URL.Path) {
			// Keep the audit actor stable ("admin" for the bootstrap path) so
			// the deny log reads naturally; the username is the principal.
			if s.logs != nil {
				s.logs.AppendWith("audit",
					fmt.Sprintf("%s %s -> 403 (rbac:denied role=%s)", r.Method, r.URL.Path, role),
					actor, auth.ClientIPFromRequest(r), s.nowT())
			}
			writeError(w, http.StatusForbidden, errors.New("insufficient role for this operation"))
			return
		}
		ctx := context.WithValue(r.Context(), ctxActor, actor)
		ctx = context.WithValue(ctx, ctxActorIP, auth.ClientIPFromRequest(r))
		ctx = context.WithValue(ctx, ctxUser, info.Username) // raw username (may be "")
		ctx = context.WithValue(ctx, ctxRole, role)
		ctx = context.WithValue(ctx, ctxSession, info)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// rbacAllowed reports whether a caller with the given role may perform method
// on path. The model is a strict superset chain admin ⊇ operator ⊇ viewer:
//
//   - viewer:  read-only. Every GET/HEAD is allowed; every mutation
//     (POST/PUT/DELETE) is denied.
//   - operator: everything viewer can do, plus mutations on the operational
//     surface (nodes, sources, import, check, fetch, drain, distribute,
//     diagnostics). Denied: user management (/api/users*), backup/restore
//     (/api/backup, /api/restore), config import/export (/api/config/import,
//     /api/config/export), and entry key management (/api/entry/keys) — those
//     are admin-only.
//   - admin:   everything.
//
// API-key callers never reach this function (they are scoped to
// /api/distribute* in authMiddleware before RBAC). An empty role is treated
// as admin (the legacy password-only / dev path) so neither is locked out.
//
// Path matching is prefix-based so sub-routes (e.g. /api/users/{id}/enable-2fa)
// inherit their parent's rule.
func rbacAllowed(role, method, path string) bool {
	if strings.HasPrefix(path, "/api/entry/clients") {
		return role == "" || role == string(store.RoleAdmin)
	}
	if strings.HasPrefix(path, "/api/subscription-grants") {
		return role == "" || role == string(store.RoleAdmin)
	}
	if role == "" || role == string(store.RoleAdmin) {
		return true
	}
	// Every role may read.
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		// Admin-only reads. User management (GET /api/users*) enumerates
		// principals (usernames + roles); GET /api/config/export?include_secrets=true
		// returns cleartext secrets; GET /api/entry/keys returns key material.
		// A viewer/operator must not exfiltrate any of these via a GET, so all
		// three prefixes are gated to admin here, mirroring the mutation switch
		// below. Everything else (nodes, sources, stats, redacted GET /api/config,
		// diagnostics) is readable by any authenticated role.
		if strings.HasPrefix(path, "/api/users") ||
			strings.HasPrefix(path, "/api/config/export") ||
			strings.HasPrefix(path, "/api/entry/keys") {
			return role == string(store.RoleAdmin)
		}
		return true
	}

	// Mutations from here down.
	if path == "/api/selections" || strings.HasPrefix(path, "/api/selections/") {
		return true
	}
	if strings.HasPrefix(path, "/api/probes") && !strings.HasSuffix(path, "/check") && !strings.HasSuffix(path, "/cancel") {
		return role == string(store.RoleAdmin)
	}
	switch {
	case strings.HasPrefix(path, "/api/users"), strings.HasPrefix(path, "/api/backup"), strings.HasPrefix(path, "/api/restore"), strings.HasPrefix(path, "/api/entry/keys"):
		// User management + backup/restore + entry key CRUD are admin-only. The
		// GET branch above already gates reading key material to admin, and the
		// README documents /api/entry/keys as admin-only; the mutation branch
		// must match, or an operator could mint/rotate the distribution keys it
		// is not allowed to read.
		return role == string(store.RoleAdmin)
	case strings.HasPrefix(path, "/api/config/export"), strings.HasPrefix(path, "/api/config/import"):
		// Config import/export is admin-only (export can include_secrets, import
		// rewrites the whole runtime config).
		return role == string(store.RoleAdmin)
	}
	// Everything else (nodes, sources, import, check, fetch, drain, distribute,
	// diagnostics, PUT /api/config) is an operator mutation.
	return role != string(store.RoleViewer)
}

// auditMiddleware records a level="audit" log entry for mutating requests
// (POST/PUT/DELETE) after the handler runs, plus a curated set of sensitive
// GETs that read secrets or config (/api/config, /api/entry/keys, /api/backup).
// The entry captures method, path, status, and the actor + client IP populated
// by authMiddleware, giving an accountability trail for every write operation
// and every secret-reading read. Other GETs are not audited (they do not change
// state and would flood the log); login success/failure is audited separately
// in handleLogin because the actor is not yet established when the middleware
// runs (login *establishes* the session).
func (s *Server) auditMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Non-mutating methods pass through unaudited unless they hit one of the
		// sensitive read prefixes (secrets/config/backup).
		auditable := r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete
		if !auditable {
			if !sensitiveReadPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
		}
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if s.logs == nil {
			return
		}
		actor := actorFromContext(r.Context())
		ip := ipFromContext(r.Context(), r)
		s.logs.AppendWith("audit", fmt.Sprintf("%s %s -> %d (%s)",
			r.Method, r.URL.Path, ww.Status(), actor), actor, ip, s.nowT())
	})
}

// sensitiveReadPath reports whether a GET path reads material the operator
// would want audited even though it is not a mutation: the live config (which
// echoes auth/entry secrets), the entry API keys list (key material), and the
// backup download (full data snapshot). Prefix match keeps it cheap and
// future-proof as sub-routes are added.
func sensitiveReadPath(p string) bool {
	for _, prefix := range sensitiveReadPrefixes {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// sensitiveReadPrefixes is the curated set of GET paths audited by
// auditMiddleware in addition to all mutations.
var sensitiveReadPrefixes = []string{
	"/api/config",
	"/api/entry/keys",
	"/api/backup",
}

// bearerToken extracts the token from the Authorization: Bearer header.
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return ""
	}
	// The 7-byte "bearer " prefix was already confirmed case-insensitively
	// above, so the opaque token begins at byte 7 of the original header.
	// Slice the original h (not the lowercased copy) to preserve the token's
	// own bytes — a bearer token is opaque and its case may matter.
	return strings.TrimSpace(h[7:])
}

// WebSocket's explicit token takes precedence over ambient browser cookies.
func tokenFromRequest(r *http.Request) string {
	if tok := bearerToken(r); tok != "" {
		return tok
	}
	if r.URL.Path == "/api/ws" && r.URL.Query().Has("token") {
		return r.URL.Query().Get("token")
	}
	if c, err := r.Cookie("session"); err == nil {
		return c.Value
	}
	return r.URL.Query().Get("token")
}

// --- helpers ---------------------------------------------------------------

// writeJSON encodes v as JSON with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes a JSON error envelope.
func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// unknownFormatErr returns the 400 error for an unsupported export/subscription format.
func unknownFormatErr(format string) error { return fmt.Errorf("unknown format %q", format) }

// parseBool parses the loose truthy/falsy values used in query strings.
func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "y", "on":
		return true, nil
	case "0", "false", "no", "n", "off":
		return false, nil
	}
	return strconv.ParseBool(s)
}

// parsePage returns (page, size) clamped to valid bounds.
func parsePage(pageStr, sizeStr string) (int, int) {
	page, _ := strconv.Atoi(pageStr)
	if page <= 0 {
		page = 1
	}
	size, _ := strconv.Atoi(sizeStr)
	if size <= 0 {
		size = 25
	}
	if size > 500 {
		size = 500
	}
	return page, size
}

// formatTime returns an RFC3339 string or "" for the zero time.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ptrTime returns a *string (nil for zero time) for nullable JSON fields.
func ptrTime(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	ts := t.UTC().Format(time.RFC3339)
	return &ts
}

// boolPtr returns a pointer to b.
func boolPtr(b bool) *bool { return &b }

// writeFile is a small indirection so tests can replace persistence.
var writeFile = func(path string, data []byte) error {
	return defaultWriteFile(path, data)
}

// nowT returns the server's clock.
func (s *Server) nowT() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

func (s *Server) userLock(username string) *sync.Mutex {
	v, _ := s.userLocks.LoadOrStore(username, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// listenerActive reports whether the entry listener is running (for stats /api
// "0 if listener disabled").
func (s *Server) listenerActive() bool {
	if s.entry != nil {
		h, socks := s.entry.Active()
		return h || socks
	}
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Entry.HTTPPort > 0 || s.cfg.Entry.SOCKSPort > 0
}

// currentMode reflects the running listeners; mode changes take effect on restart.
func (s *Server) currentMode() string {
	mode := s.startupConfig.Mode
	if mode == "" {
		return "proxy"
	}
	return mode
}
