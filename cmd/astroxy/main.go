// Package main is the Astroxy entrypoint. It loads configuration, opens the
// store, builds the geo resolver, source manager, checker and scheduler, wires
// the REST+WS API, embeds the SPA, and serves on the configured address with
// graceful shutdown on SIGINT/SIGTERM.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/api"
	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/clash"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/download"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/ipquality"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/nodelock"
	"github.com/Stargazing-Studio/Astroxy/internal/outboundengine"
	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
	"github.com/Stargazing-Studio/Astroxy/internal/web"
)

// version is the build identifier printed by --version / startup banner. Kept
// in sync with api.version (internal/api/api.go) — both must read 0.2.0-dev.
var version = "0.2.0-dev"

// parseGeoInterval parses an MMDB refresh-interval string (e.g. "24h"); a parse
// error or non-positive duration falls back to 24h.
func parseGeoInterval(s string) time.Duration {
	if s == "" {
		return 24 * time.Hour
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 24 * time.Hour
	}
	return d
}

// ipqualityAdapter bridges ipquality.Evaluator to the checker's
// QualityEvaluator interface (which redeclares the result type so the checker
// package stays decoupled from ipquality). It is a thin field-copy shim.
type ipqualityAdapter struct {
	e *ipquality.Evaluator
}

func (a *ipqualityAdapter) Enabled() bool { return a.e.Enabled() }

func (a *ipqualityAdapter) Evaluate(ctx context.Context, ip string) checker.QualityResult {
	q := a.e.Evaluate(ctx, ip)
	return checker.QualityResult{Score: q.Score, Type: q.Type, ASN: q.ASN, Org: q.Org}
}

// run is the entrypoint; split out for testability.
func run(args []string) int {
	if len(args) > 0 && (args[0] == "exec" || args[0] == "env") {
		return runClientCLI(args[0], args[1:], os.Stdout, os.Stderr)
	}
	if len(args) > 0 && args[0] == "probe" {
		return runProbe(args[1:])
	}
	fs := flag.NewFlagSet("astroxy", flag.ContinueOnError)
	cfgPath := fs.String("config", "configs/config.yaml", "path to config file")
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Printf("Astroxy %s\n", version)
		return 0
	}

	cfg, created, err := config.LoadOrCreate(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		return 1
	}
	if created {
		fmt.Fprintf(os.Stderr, "created default config: %s\n", *cfgPath)
	}
	// Leveled application logger. config.LogLevel (config.go) is now a live
	// field: ParseLevel maps it to a Level and every appLog.Debugf/Infof/...
	// call below threshold is a no-op. We keep a process-wide instance so the
	// startup banner, listeners, and shutdown all share the same threshold.
	// PUT /api/config changes to log_level require a restart to take effect
	// (the running appLog keeps its initial level) — documented in
	// API_CONTRACT.md §8 as a known limitation; hot-reload is a P2 item.
	// ParseLevel falls back to Info on any unrecognized value, so an invalid
	// level (already rejected by config.Validate) degrades to the default
	// rather than aborting startup.
	appLevel, _ := logx.ParseLevel(cfg.LogLevel)
	appLog := logx.New(appLevel, nil)
	appLog.Infof("Astroxy %s — mode=%s, %d sources, api=%s", version, cfg.Mode, len(cfg.Sources), cfg.API.Addr)

	// Store.
	st, err := store.Open(cfg.Store)
	if err != nil {
		appLog.Errorf("open store: %v", err)
		return 1
	}
	defer st.Close()
	nodeWriteGuard := nodelock.New()

	resolver, closeGeo, err := buildGeoResolver(cfg, appLog)
	if err != nil {
		appLog.Errorf("geo: %v", err)
		return 1
	}
	defer closeGeo()

	// IP-quality evaluator (offline only). Downloads the ASN MMDB + VPN CIDR +
	// Tor exit lists into the geo dir, hot-swaps them into the evaluator on a
	// schedule, and scores each alive node's EXIT IP. Empty URL lists disable
	// the corresponding signal; all-empty disables scoring (the evaluator stays
	// disabled and the checker skips step 5).
	qualityEval := ipquality.New()
	proxyPolicy, err := netguard.NewWithDNS(cfg.Outbound.ProxyAllowedCIDRs, cfg.Outbound.ProxyDNS)
	if err != nil {
		appLog.Errorf("outbound: %v", err)
		return 1
	}
	defer proxyPolicy.CloseIdleConnections()
	fetchPolicy, err := netguard.New(cfg.Outbound.FetchAllowedCIDRs)
	if err != nil {
		appLog.Errorf("outbound: %v", err)
		return 1
	}
	downloadTransport, err := download.New(fetchPolicy, cfg.Outbound.FetchProxy)
	if err != nil {
		appLog.Errorf("download proxy: %v", err)
		return 1
	}
	defer downloadTransport.CloseIdleConnections()
	// Checker.
	var engine proxydial.OutboundEngine
	if cfg.Engine.Enabled {
		core, err := outboundengine.New(context.Background(), cfg.Engine, proxyPolicy, !cfg.Outbound.AllowInsecureProxyTLS, func(ctx context.Context) ([]model.Proxy, error) { return st.List(ctx, store.Filter{}) })
		if err != nil {
			appLog.Errorf("engine: %v", err)
			return 1
		}
		defer core.Close()
		engine = core
	}
	chk := checker.New(cfg.Checker.Concurrency, cfg.Checker.TimeoutS,
		cfg.Checker.SpeedtestURL, cfg.Checker.DownloadBytes,
		checker.WithEngine(engine),
		checker.WithGeoResolver(resolver),
		checker.WithEndpointPolicy(proxyPolicy),
		checker.WithTLSVerification(!cfg.Outbound.AllowInsecureProxyTLS),
		checker.WithTargets(cfg.Checker.Targets),
		checker.WithScenarios(cfg.Checker.Scenarios, fetchPolicy),
		checker.WithSpeedtestFallbacks(cfg.Checker.SpeedtestFallbacks),
		checker.WithEchoURLs(cfg.Checker.EgressEchoURLs),
		checker.WithQualityEvaluator(&ipqualityAdapter{e: qualityEval}),
	)

	qualityUpdater := ipquality.NewUpdater(cfg.IPQuality.Dir,
		cfg.IPQuality.ASNSources, cfg.IPQuality.VPNSources, cfg.IPQuality.TorSources,
		cfg.IPQuality.IP2ProxySources,
		parseGeoInterval(cfg.IPQuality.RefreshInterval), qualityEval,
		ipquality.WithAfterRefresh(func(ctx context.Context) {
			if err := rescoreIPQuality(ctx, st, nodeWriteGuard, chk); err != nil {
				appLog.Warnf("ipquality: rescore: %v", err)
			}
		}),
		ipquality.WithUpdaterUserAgent(cfg.UserAgent),
		ipquality.WithUpdaterClient(&http.Client{Transport: downloadTransport, Timeout: 90 * time.Second}),
		ipquality.WithUpdaterLogger(func(format string, args ...any) {
			appLog.Infof("ipquality: "+format, args...)
		}),
	)
	qualityUpdater.InitialBuild()
	if qualityEval.Enabled() {
		appLog.Infof("ipquality: evaluator ready (asn+vpn+tor+ip2 from disk); refreshing in background")
	} else {
		appLog.Infof("ipquality: no local DBs yet; downloading in background")
	}
	qualityCtx, qualityCancel := context.WithCancel(context.Background())
	go qualityUpdater.Start(qualityCtx)
	defer func() { qualityCancel(); qualityUpdater.Stop() }()

	// Sources. The store is the single source of truth for the live source set:
	// seed configured sources into it on first run, then build the manager from
	// the persisted records so CRUD, startup recovery, periodic fetch and manual
	// refresh all read the same set. Building from the store (not cfg.Sources)
	// means a source deleted via the API stays deleted across restarts instead of
	// being re-seeded from config.yaml.
	fetcher := source.NewHTTPFetcherWithTransport(cfg.UserAgent, downloadTransport)
	if err := seedSources(st, cfg); err != nil {
		appLog.Errorf("seed sources: %v", err)
		return 1
	}
	storeSources, err := st.ListSources(context.Background())
	if err != nil {
		appLog.Errorf("list sources: %v", err)
		return 1
	}
	mgrCfg := *cfg
	mgrCfg.Sources = source.ConfigFromStoreSources(storeSources)
	mgr, err := source.NewManager(&mgrCfg, fetcher)
	if err != nil {
		appLog.Errorf("source manager: %v", err)
		return 1
	}

	// Seed the bootstrap admin user when the users store is empty so a fresh
	// deployment has a known-managed account to log in with (RBAC, C9). The
	// password is bcrypt-hashed from cfg.Auth.Password — the same value the
	// legacy password-only Login path checks — so the console password and the
	// admin user's password stay in lockstep. Idempotent: a non-empty users
	// store is left untouched so an operator who has added/removed accounts
	// never has their set clobbered on restart.
	if err := seedUsers(st, cfg, appLog); err != nil {
		appLog.Errorf("seed users: %v", err)
		return 1
	}

	// --- v2 subsystems: shared eventbus, metrics, log buffer, entry listener.
	bus := eventbus.New()
	// Metrics are constructed only when enable_metrics is true (R19). When
	// disabled, mtr stays nil: the public /metrics route is not registered, the
	// traffic publisher is skipped, and the entry/scheduler metrics are left
	// unwired (both have nil-safe no-op fallbacks). mtr is a concrete
	// *metrics.Metrics so it is safe to pass to the value-typed consumers; the
	// interface-typed options are appended conditionally below to avoid the
	// typed-nil-interface trap (a nil *Metrics stored in a non-nil interface
	// would defeat the no-op fallbacks and panic on first use).
	var mtr *metrics.Metrics

	// C6: durable audit log. Append every audit/sensitive entry to a rolling
	// JSONL file under the data dir so a restart cannot erase the audit trail.
	// Best-effort: the in-memory ring stays the source of truth for /api/logs
	// and the file write runs on a bounded background goroutine that drops
	// entries when full rather than blocking the hot audit path. An empty or
	// unwritable path disables persistence (the buffer degrades to the pure
	// in-memory ring) so a read-only data dir never aborts startup.
	logs, auditFile := newAuditBuffer(cfg.Store.Path, cfg.Store.Driver, cfg.Store.DSN)

	// Bridge bus log events into the log buffer so /api/logs surfaces runtime
	// messages (fetch/check failures emitted by the scheduler).
	go bridgeLogs(bus, logs)

	// Authenticator: cfg.Auth.Password defaults to "admin" in config.ApplyDefaults,
	// so protected routes always require a login unless the password is empty
	// (explicitly set to "" in config disables auth).
	var authenticator *auth.Authenticator
	if cfg.Auth.Password != "" {
		// Persist sessions so logins survive restarts (auth.WithTokenStore).
		// The concrete store exposes a TokenStore() adapter over its backing
		// database (bbolt's sessions bucket or the SQL "sessions" table) so
		// we attach it through a backend-agnostic interface without the caller
		// knowing whether bbolt or SQL is in use.
		var tokenStore auth.TokenStore
		type tokenStoreProvider interface{ TokenStore() auth.TokenStore }
		if tsp, ok := st.(tokenStoreProvider); ok {
			tokenStore = tsp.TokenStore()
		}
		opts := []auth.Option{}
		if tokenStore != nil {
			opts = append(opts, auth.WithTokenStore(tokenStore))
		}
		authenticator = auth.New(cfg.Auth.Password, opts...)
		// C4: warn loudly when the operator is still on the well-known default
		// password so first-run deployments are not silently wide open.
		if cfg.Auth.Password == auth.DefaultPassword {
			appLog.Warnf("SECURITY: using default password %q — change it via the settings page or config.yaml before exposing the API", auth.DefaultPassword)
		}
	} else {
		// M3: auth is explicitly disabled (empty auth.password). Every protected
		// route is wide open — authMiddleware short-circuits to anonymous-admin,
		// so any network-reachable caller can read secrets, mutate config, and
		// manage users. Warn loudly so this never ships exposed by accident.
		appLog.Warnf("SECURITY: auth disabled (empty auth.password) — all API endpoints are open to any caller; do not expose this instance to untrusted networks")
	}

	// Sticky lease persistence (optional). When lease_store_path is set, open a
	// bbolt-backed lease store that snapshots leases on shutdown and restores
	// them on startup. Empty path = pure in-memory (default, no-op).
	var leaseStore *sticky.BoltLeaseStore
	if (cfg.Entry.Sticky.Enabled || len(cfg.Entry.Profiles) > 0) && cfg.Entry.Sticky.LeaseStorePath != "" {
		ls, err := sticky.OpenBoltLeaseStore(cfg.Entry.Sticky.LeaseStorePath)
		if err != nil {
			appLog.Errorf("open lease store: %v", err)
			return 1
		}
		leaseStore = ls
		defer leaseStore.Close()
		appLog.Infof("sticky: lease persistence enabled at %s", cfg.Entry.Sticky.LeaseStorePath)
	}

	// Entry listener (HTTP CONNECT + SOCKS5). Constructed unconditionally so the
	// health endpoint reports listener state; Start is a no-op when disabled.
	entryOpts := []entry.Option{
		entry.WithProxyPolicy(proxyPolicy),
		entry.WithTLSVerification(!cfg.Outbound.AllowInsecureProxyTLS),
		entry.WithBlacklister(storeBlacklister{st: st, guard: nodeWriteGuard}),
		entry.WithEventBus(bus),
		entry.WithLogger(appLog),
	}
	entryOpts = append(entryOpts, leaseStoreEntryOpts(leaseStore)...)
	if cfg.EnableMetrics {
		mtr = metrics.New(24) // 24-bucket traffic time-series.
		entryOpts = append(entryOpts, entry.WithRecorder(mtr))
	}
	entryOpts = append(entryOpts, entry.WithEngine(engine))
	entryOpts = append(entryOpts, entry.WithConnectionLogs(logs), entry.WithUsage(&usage.Ledger{Store: st}))
	var srv *api.Server
	groupRuntime := &selection.Runtime{Store: st, View: func() selection.ViewProjector { return srv.ProbeViewProjector() }}
	entrySvc := entry.New(entryRuntimeConfig(cfg), &storeNodeSource{st: st, engine: engine, groups: groupRuntime}, entryOpts...)

	// Scheduler.
	// Lease-aware reaping: when sticky is enabled, hand the scheduler a live
	// per-egress-IP lease counter so reaperLoop retains expired nodes still
	// serving active sticky leases instead of yanking them out from under
	// live clients. When sticky is disabled the counter is nil and the reaper
	// falls back to store.DeleteStale unchanged. Gated on Enabled so an
	// operator who disabled sticky never pays the per-tick List+walk cost.
	var leaseLookup func(egressIP string) int64
	if cfg.Entry.Sticky.Enabled || len(cfg.Entry.Profiles) > 0 {
		leaseLookup = entrySvc.LeaseLoadStats().Count
	}
	// nodeWriteGuard is the ONE node read-modify-write lock shared by the
	// scheduler (saveFetched/persistCheckedBatch) and the api server
	// (persistProbe). The two paths Get→merge→Save the same node from different
	// packages; without a shared lock a writeback from one landing inside the
	// other's Get→Save window reverted Raw/Transport/Name/credentials to the
	// reader's pre-read snapshot. One instance, injected into both below.
	schedOpts := []scheduler.Option{
		scheduler.WithEventBus(bus),
		scheduler.WithSourceStore(st),
		scheduler.WithSourceManager(mgr),
		scheduler.WithLogger(appLog),
		scheduler.WithLeaseLookup(leaseLookup),
		scheduler.WithActiveLookup(entrySvc.ActiveNodeConnections),
		scheduler.WithNodeWriteGuard(nodeWriteGuard),
	}
	if cfg.EnableMetrics {
		schedOpts = append(schedOpts, scheduler.WithMetrics(mtr))
	}
	// Source-specific intervals override this global default.
	sched := scheduler.New(nil, chk, st, scheduler.Config{
		FetchInterval:    cfg.EffectiveRefreshInterval(),
		CheckInterval:    cfg.CheckInterval(),
		RefreshOnStartup: cfg.RefreshOnStartup,
		NodeTTL:          time.Duration(cfg.Scheduler.NodeTTLS) * time.Second,
		ReaperInterval:   time.Duration(cfg.Scheduler.ReaperIntervalS) * time.Second,
		DisableFetch:     !cfg.AutoRefresh,
		Cleanup:          *cfg.Scheduler.Cleanup,
		ProbeParameters:  probe.Parameters{Scenarios: cfg.Checker.Scenarios, CheckTargets: cfg.Checker.Targets, Targets: append([]string{cfg.Checker.SpeedtestURL}, cfg.Checker.SpeedtestFallbacks...), EchoURLs: append([]string(nil), cfg.Checker.EgressEchoURLs...)},
	}, schedOpts...)

	// API server. The per-IP rate limiter protecting the /distribute read
	// surface is constructed inside the api package via WithDistributeRateLimit
	// (the limiter type is unexported, so main cannot build it directly). The
	// sweeper that prunes idle buckets is started below once the server exists.
	// Declared before New so the config-save hook closure below can call
	// srv.SetSubToken on the live server.

	srv = api.New(st, sched, cfg, *cfgPath,
		api.WithRestoreCallback(groupRuntime.Invalidate),
		api.WithClashOptions(clash.Options{URLTestURL: cfg.Checker.SpeedtestURL}),
		api.WithAuth(authenticator),
		api.WithSubToken(cfg.Auth.SubToken),
		api.WithEventBus(bus),
		api.WithLogBuffer(logs),
		api.WithMetrics(mtr),
		api.WithEntry(entrySvc),
		api.WithKeyManager(entrySvc),
		api.WithChecker(chk),
		api.WithEngine(engine),
		api.WithDistributeRateLimit(cfg.API.DistributeRate, cfg.API.DistributeBurst),
		// Share the live source.Manager + HTTP fetcher with the API so a Sources
		// admin-page create/update/delete can hot-rebuild the in-memory source set
		// (s.sourceMgr.Rebuild) and the scheduler's next FetchAll sees the change
		// without a restart. The same *source.Manager pointer is held by the
		// scheduler, so the API and scheduler observe one live set.
		api.WithSourceManager(mgr),
		api.WithSourceFetcher(fetcher),
		// Share the ONE node write guard with the scheduler so a live
		// /api/nodes/:id/probe writeback and a scheduled fetch/check writeback
		// are mutually exclusive instead of clobbering each other.
		api.WithNodeWriteGuard(nodeWriteGuard),
		// Push live config updates into the running services. Three hot-swap
		// paths converge here on every PUT /api/config:
		//   - entry API keys + routing rules: swapped via the dedicated engines.
		//   - scheduler cadence (fetch/check/reaper intervals, NodeTTL) + entry
		//     runtime policy (selector strategy, blacklist threshold, SSRF
		//     filter): swapped via UpdateConfig, taking effect on the next tick /
		//     next connection without a listener restart.
		//   - the in-memory source set: rebuilt so a config save that toggles a
		//     source's Enabled flag or edits its URL is reflected by the next
		//     FetchAll.
		// Listener-level fields (ports / bind / mode) cannot be hot-swapped;
		// ApplySettings.requiresReload still reports those so the UI prompts for
		// a restart. The config file + s.cfg are already persisted+swapped by the
		// time onSave runs, so a Rebuild failure here is logged but NOT fatal —
		// the persisted YAML is the source of truth and the next restart re-reads
		// it; failing the whole save would surface a 500 for an otherwise-good
		// commit and confuse the operator.
		api.WithConfigSaveHook(func(updated *config.Config) error {
			groupRuntime.Invalidate()
			entrySvc.UpdateRules(toEntryRules(updated.Entry.Rules))
			// Push the new checker timeout into the already-constructed Checker so
			// health_check_timeout takes effect without a restart (R19).
			chk.SetTimeoutS(updated.Checker.TimeoutS)
			chk.SetTargets(updated.Checker.Targets)
			chk.SetScenarios(updated.Checker.Scenarios)
			// Rotate the live subscription token so an auth.sub_token change takes
			// effect without a restart (R38). The value is never logged.
			srv.SetSubToken(updated.Auth.SubToken)
			sched.UpdateConfig(scheduler.Config{
				FetchInterval:    updated.EffectiveRefreshInterval(),
				CheckInterval:    updated.CheckInterval(),
				RefreshOnStartup: updated.RefreshOnStartup,
				NodeTTL:          time.Duration(updated.Scheduler.NodeTTLS) * time.Second,
				ReaperInterval:   time.Duration(updated.Scheduler.ReaperIntervalS) * time.Second,
				DisableFetch:     !updated.AutoRefresh,
				Cleanup:          *updated.Scheduler.Cleanup,
				ProbeParameters:  probe.Parameters{Scenarios: updated.Checker.Scenarios, CheckTargets: updated.Checker.Targets, Targets: append([]string{updated.Checker.SpeedtestURL}, updated.Checker.SpeedtestFallbacks...), EchoURLs: append([]string(nil), updated.Checker.EgressEchoURLs...)},
			})
			entrySvc.UpdateConfig(entryRuntimeConfig(updated))
			// Rebuild the live source set from the store (the single source of
			// truth), not from updated.Sources: a settings save must not revert
			// sources created/disabled/deleted via the Sources CRUD API.
			if storeSrcs, err := st.ListSources(context.Background()); err != nil {
				appLog.Errorf("config save: list sources failed: %v", err)
				logs.Append("error", "config save: list sources failed: "+err.Error())
			} else {
				rbCfg := *updated
				rbCfg.Sources = source.ConfigFromStoreSources(storeSrcs)
				if err := mgr.Rebuild(&rbCfg, fetcher); err != nil {
					appLog.Errorf("config save: source rebuild failed: %v", err)
					logs.Append("error", "source rebuild failed: "+err.Error())
				}
			}
			// Hot-swap the log level too: log_level is a live field (see logx),
			// so a PUT /api/config that changes it takes effect immediately
			// instead of waiting for a restart. ParseLevel maps the config
			// string to a Level; an empty/unparseable value is a no-op (the
			// running logger keeps its current level) rather than a hard error,
			// since the persisted YAML already passed config.Validate.
			if lvl, ok := logx.ParseLevel(updated.LogLevel); ok == nil {
				appLog.SetLevel(lvl)
			}
			return nil
		}),
	)
	router := chi.NewRouter()
	router.Mount("/", srv.APIRouter())
	mountSPA(router, web.FS())

	httpServer := &http.Server{
		Addr:         cfg.API.Addr,
		Handler:      router,
		ReadTimeout:  secsDuration(cfg.API.ReadTimeoutS),
		WriteTimeout: secsDuration(cfg.API.WriteTimeoutS),
		IdleTimeout:  secsDuration(cfg.API.IdleTimeoutS),
	}

	// Graceful shutdown on SIGINT/SIGTERM. `stop` also signals the rate-limit
	// sweeper and the traffic-publish goroutine to exit.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Prune idle rate-limit buckets hourly until shutdown.
	srv.StartDistributeSweeper(ctx.Done(), time.Hour)

	// Periodically publish an EventTraffic sample so /api/events and the WS
	// "traffic" channel reflect cumulative throughput. Totals() returns the
	// process-wide cumulative counters, so each event carries the running
	// grand total (not a delta) — clients diff against the previous sample.
	// A zero traffic_sample_interval_s disables publishing entirely.
	startTrafficPublisher(ctx, bus, mtr, cfg.API.TrafficSampleIntervalS)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); srv.RunAlerts(ctx) }()
	wg.Add(1)
	go func() {
		defer wg.Done()
		appLog.Infof("api listening on %s", cfg.API.Addr)
		var err error
		if cfg.API.CertFile != "" {
			err = httpServer.ListenAndServeTLS(cfg.API.CertFile, cfg.API.KeyFile)
		} else {
			err = httpServer.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			appLog.Errorf("http server: %v", err)
		}
	}()

	// Start the scheduler loops. Track the goroutine in wg so graceful shutdown
	// waits for the fetch/check loops to drain — Start blocks until ctx is
	// cancelled (its internal wg waits on fetchLoop/checkLoop), so this goroutine
	// returns after ctx.Done() without leaking. A dedicated Stop method would be
	// redundant: ctx cancellation already halts both loops, and the only
	// in-flight work the loops own is the ticker-driven tick + the manual-trigger
	// runCheckWithJob background goroutines, which all observe ctx as well.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := sched.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			appLog.Errorf("scheduler: %v", err)
		}
	}()

	// Restore persisted sticky leases before the entry listener starts serving.
	// Restore rebuilds the in-memory lease table under the table mutex; calling
	// it before Start avoids racing the decision path. A failure is non-fatal:
	// the table is left empty and the service starts with fresh lease creation.
	if err := entrySvc.RestoreLeases(ctx); err != nil {
		appLog.Errorf("restore sticky leases: %v", err)
	}

	// Start the entry listeners (no-op when disabled). In distributor mode the
	// entry listener is never started — the instance only distributes nodes.
	// Tracked in wg so graceful shutdown waits for Stop() to close the
	// listeners + drain in-flight connection handlers before the process exits.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if cfg.Mode == "distributor" {
			appLog.Infof("entry: skipped (distributor mode)")
			return
		}
		if err := entrySvc.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			appLog.Errorf("entry: %v", err)
		}
	}()

	<-ctx.Done()
	appLog.Infof("shutting down…")
	// Flip draining first so an external load balancer polling /api/health
	// immediately sees ready=false and stops sending new traffic, before we
	// start tearing down the listeners. This makes graceful shutdown visible
	// to upstreams without a race against the listener close.
	srv.SetDraining(true)
	// Stop the entry listener explicitly: Start does not block on ctx (it opens
	// the listeners and returns, serving in background goroutines tracked by the
	// service's own wg), so without Stop() those goroutines would leak and the
	// listening sockets would stay open until process exit. Stop() closes both
	// listeners and waits for in-flight handlers to finish. In distributor mode
	// Start was a no-op, so Stop is a no-op too.
	entrySvc.Stop()
	// Persist the live sticky leases after the entry listener has stopped
	// accepting new connections and in-flight handlers have drained, so the
	// snapshot captures the final lease set. Persist is a weak cache: a failure
	// is logged but does not affect shutdown.
	persistCtx, persistCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer persistCancel()
	if err := entrySvc.PersistLeases(persistCtx); err != nil {
		appLog.Errorf("persist sticky leases: %v", err)
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutCtx)
	wg.Wait()
	// Drain the audit log buffer's background persister before closing the
	// underlying file handle: logbuf.Buffer.Close() stops the drain goroutine
	// and waits for it to exit, so any queued JSONL writes are flushed to the
	// file before we close it. Closing the file first would lose buffered
	// entries; closing it at all stops the audit.log handle leak (one *os.File
	// per process) and, on Windows, releases the lock that blocked external
	// rotation of audit.log. No-op when persistence is disabled (auditFile nil).
	logs.Close()
	if auditFile != nil {
		_ = auditFile.Close()
	}
	return 0
}

// startTrafficPublisher periodically publishes an EventTraffic sample built
// from the metrics' cumulative upload/download totals. A zero interval (or a
// nil bus / nil metrics) disables it — nothing is published and no goroutine
// is started. The goroutine exits when ctx is cancelled.
func startTrafficPublisher(ctx context.Context, bus *eventbus.Bus, mtr *metrics.Metrics, intervalS int) {
	if bus == nil || mtr == nil || intervalS <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(time.Duration(intervalS) * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				up, down := mtr.Totals()
				upSpeed, downSpeed := mtr.CurrentSpeeds()
				event := eventbus.TrafficEvent(up, down, time.Now())
				event.CurrentUploadSpeed, event.CurrentDownloadSpeed = &upSpeed, &downSpeed
				bus.Publish(event)
			}
		}
	}()
}

// secsDuration converts an int seconds field to a time.Duration, returning 0
// (no timeout) when the field is unset. The http.Server zero-value means
// "no timeout" so a 0 here preserves the historical unlimited behavior.
func secsDuration(s int) time.Duration {
	if s <= 0 {
		return 0
	}
	return time.Duration(s) * time.Second
}

// toEntryAPIKeys converts the config-layer API key list to the entry-layer
// type (the two are structurally identical; the entry package keeps its own
// type so it doesn't depend on the config package).
func toEntryAPIKeys(ks []config.APIKeyConfig) []entry.APIKey {
	out := make([]entry.APIKey, len(ks))
	for i, k := range ks {
		out[i] = entry.APIKey{ID: k.ClientID("default"), Name: k.Name, Key: k.Key, KeyHash: k.KeyHash, Policy: k.Policy}
	}
	return out
}

// toEntryRules converts the config-layer rule list to the entry-layer type
// alias (entry.RuleConfig == config.RuleConfig via a type alias, so this is a
// straight copy).
func toEntryRules(rs []config.RuleConfig) []entry.RuleConfig {
	return append([]entry.RuleConfig(nil), rs...)
}

// leaseStoreEntryOpts returns the entry option attaching a persisted lease
// store, or nil when ls is nil (nothing was opened — the default pure
// in-memory deployment). The guard must live here rather than at
// entry.WithLeaseStore: that option takes the sticky.LeaseStore interface, and
// a nil *sticky.BoltLeaseStore wrapped in a non-nil interface would defeat the
// option's own nil check. The service would then call a nil-receiver store
// whose Restore/Persist return ErrLeaseStoreClosed, logging "lease store
// closed" at boot and shutdown on every default deployment.
func leaseStoreEntryOpts(ls *sticky.BoltLeaseStore) []entry.Option {
	if ls == nil {
		return nil
	}
	return []entry.Option{entry.WithLeaseStore(ls)}
}

// forwardable reports whether the entry forwarder can speak p's scheme /
// transport. It delegates to proxydial.Forwardable, the single source of truth
// shared with the /api/distribute candidate filter so the entry selector and
// the distributor never disagree on what the pool can actually forward. See
// proxydial.Forwardable for the per-scheme semantics (HTTP/HTTPS/SOCKS always
// forwardable; ss/vmess/trojan when proxydial.New succeeds; vless/hy2/anytls/
// tuic not forwardable in-process).
func forwardable(p model.Proxy) bool {
	return proxydial.Forwardable(p)
}

// storeBlacklister persists auto-blacklist decisions from the entry listener.
type storeBlacklister struct {
	st    store.Store
	guard *nodelock.Guard
}

func (b storeBlacklister) Blacklist(nodeID, reason string) error {
	b.guard.Lock()
	defer b.guard.Unlock()
	p, err := b.st.Get(context.Background(), nodeID)
	if err != nil {
		return err
	}
	if p.Status == model.StatusDisabled || !p.Enabled || (p.Status == model.StatusBlacklisted && !p.AutoBlacklisted) {
		return nil
	}
	p.Status = model.StatusBlacklisted
	p.AutoBlacklisted = true
	p.QuarantinedUntil = time.Now().Add(5 * time.Minute)
	p.NextCheckAt = p.QuarantinedUntil
	p.LatestError = reason
	return b.st.Save(context.Background(), p)
}

// Unblacklist clears a previously-persisted blacklist marker so the next
// probe/forward re-derives the node's status. It is idempotent: a node that is
// not currently blacklisted (healthy/unavailable/disabled/pending) is a no-op
// returning nil without a store write. Disabled is never cleared here — only
// the auto-blacklist marker (StatusBlacklisted) is lifted; a disabled node
// stays disabled until an operator re-enables it.
func (b storeBlacklister) Unblacklist(nodeID string) error {
	b.guard.Lock()
	defer b.guard.Unlock()
	p, err := b.st.Get(context.Background(), nodeID)
	if err != nil {
		return err
	}
	if p.Status != model.StatusBlacklisted || !p.AutoBlacklisted {
		return nil
	}
	p.Status = ""
	p.AutoBlacklisted = false
	p.QuarantinedUntil = time.Time{}
	return b.st.Save(context.Background(), p)
}

// seedSources imports configuration only before the source list is initialized.
func seedSources(st store.Store, cfg *config.Config) error {
	sources := make([]store.Source, 0, len(cfg.Sources))
	for _, sc := range cfg.Sources {
		sources = append(sources, store.Source{
			ExtractRegex: sc.ExtractRegex,
			ID:           store.SourceID(sc.Name, sc.URL), Name: sc.Name, URL: sc.URL,
			Type: sc.Type, Scheme: sc.Scheme, TimeoutS: sc.TimeoutS,
			Enabled: sc.Enabled, RefreshInterval: sc.RefreshInterval,
		})
	}
	return st.InitSources(context.Background(), sources)
}

// adminUserID is the stable ID of the bootstrap admin user seeded on first
// run. A fixed ID (rather than a hash of the username) keeps the seeded
// record addressable across restarts so re-seeding detects it and skips.
const adminUserID = "admin"

// seedUsers ensures a bootstrap admin account exists when the users store is
// empty (RBAC, C9). The password is bcrypt-hashed from cfg.Auth.Password — the
// same value the legacy password-only Login path checks — so the console
// password and the managed admin's password are the same on first run. When
// cfg.Auth.Password is empty (auth explicitly disabled), no user is seeded
// (the API stays open / dev-mode). The function is idempotent: a non-empty
// users store is left untouched, so an operator who has added their own
// accounts never has their set overwritten on restart.
//
// If cfg.Auth.Password is prefixed with "$2" it is treated as a pre-hashed
// bcrypt digest (e.g. "$2a$10$...") and stored verbatim — NOT re-hashed. This
// mirrors equalPassword's $2 detection on the legacy password-only login
// path, so an operator who pastes a bcrypt digest into auth.password in
// configs/config.yaml gets a stored PasswordHash that matches the plaintext
// they type at POST /api/auth/login (store.VerifyPassword =
// bcrypt.CompareHashAndPassword). Re-hashing here would double-hash the
// digest and break username/password login for the bootstrap admin.
func seedUsers(st store.Store, cfg *config.Config, log *logx.Logger) error {
	if cfg.Auth.Password == "" {
		return nil
	}
	ctx := context.Background()
	existing, err := st.ListUsers(ctx)
	if err != nil {
		return fmt.Errorf("list users: %w", err)
	}
	if len(existing) > 0 {
		// An admin user may already exist with a different ID (an operator who
		// created accounts via the API). Do not clobber it; the seeded admin is
		// only for the empty-store first-run case.
		return nil
	}
	var hash string
	if strings.HasPrefix(cfg.Auth.Password, "$2") {
		// Operator supplied a pre-hashed bcrypt digest in config.yaml. Store it
		// as-is so store.VerifyPassword (bcrypt.CompareHashAndPassword) at RBAC
		// login matches the plaintext the operator types — mirroring equalPassword's
		// $2 detection on the legacy password-only path. Re-hashing here would
		// double-hash the digest and break username/password login.
		hash = cfg.Auth.Password
	} else {
		h, err := store.HashPassword(cfg.Auth.Password)
		if err != nil {
			return fmt.Errorf("hash admin password: %w", err)
		}
		hash = h
	}
	u := store.User{
		ID:           adminUserID,
		Username:     "admin",
		PasswordHash: hash,
		Role:         store.RoleAdmin,
		CreatedAt:    time.Now().UTC(),
	}
	if err := st.SaveUser(ctx, u); err != nil {
		return fmt.Errorf("seed admin user: %w", err)
	}
	if log != nil {
		log.Infof("seeded bootstrap admin user %q (change its password from the Users page)", u.Username)
	}
	return nil
}

// bridgeLogs appends bus log events to the log buffer so /api/logs surfaces
// runtime messages published by the scheduler and (future) other producers.
func bridgeLogs(bus *eventbus.Bus, logs *logbuf.Buffer) {
	ch, cancel := bus.Subscribe(128)
	defer cancel()
	for ev := range ch {
		if ev.Type == eventbus.EventLog {
			level := ev.Level
			if level == "" {
				level = "info"
			}
			logs.Append(level, ev.Message, ev.Timestamp)
		}
	}
}

// newAuditBuffer builds the shared log buffer and, when possible, attaches a
// JSONL-on-disk persister so the audit trail survives restarts (C6). The file
// lives under the data dir (data/audit.log by default) and is opened in
// append mode so each process run extends it. Persistence is best-effort: the
// in-memory ring stays the source of truth for /api/logs and the file write
// runs on a bounded background goroutine inside logbuf; a full queue drops
// entries rather than blocking the hot audit path. When the data dir is not
// writable (or the path is empty) we fall back to a pure in-memory ring and
// log a warning — a read-only data dir must never abort startup.
//
// The returned io.Closer is the audit log file handle (or nil when persistence
// is disabled). The caller MUST NOT close it until after the returned buffer
// has been Close()d (which drains the background persister goroutine that
// writes through the handle); closing earlier would lose buffered writes.
func newAuditBuffer(storePath, driver, dsn string) (*logbuf.Buffer, io.Closer) {
	// Resolve the directory for the audit log. Under bbolt storePath is the db
	// file path, so its parent is the data dir. Under a SQL backend storePath is
	// usually empty (the connection lives in dsn), so fall back to "data".
	// For sqlite the DSN may be a bare file path or a "file:" URI; extract the
	// dir from a bare path, and for "file:" URIs / non-bbolt backends default to
	// "data".
	dir := ""
	if storePath != "" {
		dir = filepath.Dir(storePath)
	}
	if dir == "" || dir == "." {
		// Try to infer a local dir from the sqlite DSN when it is a bare path.
		if driver != "" && driver != "bbolt" && dsn != "" && !strings.HasPrefix(dsn, "file:") && dsn != ":memory:" {
			if d := filepath.Dir(dsn); d != "" && d != "." {
				dir = d
			}
		}
	}
	if dir == "" || dir == "." {
		dir = "data"
	}
	path := filepath.Join(dir, "audit.log")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "audit: disabled, cannot create data dir %q: %v\n", dir, err)
		return logbuf.New(logbuf.DefaultCapacity), nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "audit: disabled, cannot open %q: %v\n", path, err)
		return logbuf.New(logbuf.DefaultCapacity), nil
	}
	enc := json.NewEncoder(f)
	return logbuf.NewWithPersister(logbuf.DefaultCapacity, func(e logbuf.Entry) error {
		return enc.Encode(e)
	}), f
}

// mountSPA wires the embedded SPA as the catch-all for non-/api paths.
func mountSPA(r *chi.Mux, assets fs.FS) {
	r.NotFound(api.SPAHandler(assets).ServeHTTP)
}

func main() {
	os.Exit(run(os.Args[1:]))
}

// Ensure the web import is exercised even if mounting is refactored.
var _ = web.FS
