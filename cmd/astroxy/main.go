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
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/ipquality"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/web"
)

// version is the build identifier printed by --version / startup banner. Kept
// in sync with api.version (internal/api/api.go) — both must read 0.2.0-dev.
var version = "0.2.0-dev"

// multiFetcher aggregates RawProxy results from every enabled source. It is the
// scheduler.Fetcher adapter over the source manager. It deliberately holds a
// *source.Manager (not a snapshot slice) so each FetchAll reads the live source
// set — a Manager.Rebuild triggered by an API source edit is reflected on the
// very next fetch without restarting the process.
type multiFetcher struct {
	mgr    *source.Manager
	logger *logx.Logger
}

func (m *multiFetcher) FetchAll(ctx context.Context) ([]model.RawProxy, error) {
	var all []model.RawProxy
	for _, s := range m.mgr.Sources() {
		raws, err := s.Fetch(ctx)
		if err != nil {
			m.logger.Warnf("source %s: %v", s.Name(), err)
			continue
		}
		for i := range raws {
			raws[i].Source = s.Name()
		}
		all = append(all, raws...)
	}
	return all, nil
}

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

func (a *ipqualityAdapter) Evaluate(ctx context.Context, ip string) checker.QualityResult {
	q := a.e.Evaluate(ctx, ip)
	return checker.QualityResult{Score: q.Score, Type: q.Type, ASN: q.ASN, Org: q.Org}
}

// run is the entrypoint; split out for testability.
func run(args []string) int {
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

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		return 1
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

	// Geo resolver. Three strategies, in priority order:
	//  1. Multi-source offline MMDB federation (cfg.Geo.MMDBSources): the
	//     updater downloads several MMDBs, hot-reloads them on a schedule, and
	//     the multiResolver queries them in priority order — no online rate
	//     limits, and one source's blind spots are covered by another. This is
	//     the default for "actually usable" pools at scale.
	//  2. Single offline MMDB (cfg.Geo.MMDBPath).
	//  3. Online http resolver (ip-api.com) — the no-MMDB fallback.
	var resolver geo.Resolver
	if len(cfg.Geo.MMDBSources) > 0 {
		multi := geo.NewMultiResolver()
		updater := geo.NewMMDBUpdater(cfg.Geo.MMDBDir, cfg.Geo.MMDBSources,
			parseGeoInterval(cfg.Geo.MMDBRefreshInterval), multi,
			geo.WithMMDBUserAgent(cfg.UserAgent),
			geo.WithMMDBLogger(func(format string, args ...any) {
				appLog.Infof("geo: "+format, args...)
			}),
		)
		updater.InitialBuild() // populate from any already-downloaded MMDBs
		if multi.SourceCount() == 0 {
			appLog.Infof("geo: no local MMDB yet; downloading %d sources in background", len(cfg.Geo.MMDBSources))
		} else {
			appLog.Infof("geo: federated %d MMDB source(s) from disk; refreshing in background", multi.SourceCount())
		}
		geoCtx, geoCancel := context.WithCancel(context.Background())
		go updater.Start(geoCtx)
		defer func() { geoCancel(); updater.Stop() }()
		resolver = multi
	} else if cfg.Geo.MMDBPath != "" {
		if r, err := geo.NewMMDBResolver(cfg.Geo.MMDBPath); err == nil {
			resolver = r
			appLog.Infof("geo: using MMDB resolver (%s)", cfg.Geo.MMDBPath)
		} else {
			appLog.Warnf("geo: MMDB %s unavailable (%v), falling back to online resolver", cfg.Geo.MMDBPath, err)
		}
	}
	if resolver == nil {
		resolver = geo.NewHTTPResolver(cfg.Geo.OnlineURL, geo.WithResolverTimeout(time.Duration(cfg.Geo.TimeoutS)*time.Second))
		appLog.Infof("geo: using online resolver (%s)", cfg.Geo.OnlineURL)
	}
	_ = resolver // used by the checker below

	// IP-quality evaluator (offline only). Downloads the ASN MMDB + VPN CIDR +
	// Tor exit lists into the geo dir, hot-swaps them into the evaluator on a
	// schedule, and scores each alive node's EXIT IP. Empty URL lists disable
	// the corresponding signal; all-empty disables scoring (the evaluator stays
	// disabled and the checker skips step 5).
	qualityEval := ipquality.New()
	qualityUpdater := ipquality.NewUpdater(cfg.IPQuality.Dir,
		cfg.IPQuality.ASNSources, cfg.IPQuality.VPNSources, cfg.IPQuality.TorSources,
		cfg.IPQuality.IP2ProxySources,
		parseGeoInterval(cfg.IPQuality.RefreshInterval), qualityEval,
		ipquality.WithUpdaterUserAgent(cfg.UserAgent),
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

	// Sources.
	fetcher := source.NewHTTPFetcher(cfg.UserAgent)
	mgr, err := source.NewManager(cfg, fetcher)
	if err != nil {
		appLog.Errorf("source manager: %v", err)
		return 1
	}
	mf := &multiFetcher{mgr: mgr, logger: appLog}

	// Seed configured sources into the store so the Sources admin page and
	// per-source refresh (RefreshSource) can resolve them by id. Idempotent:
	// existing records (matched by SourceID) keep their runtime state.
	if err := seedSources(st, cfg); err != nil {
		appLog.Errorf("seed sources: %v", err)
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

	// Checker.
	chk := checker.New(cfg.Checker.Concurrency, cfg.Checker.TimeoutS,
		cfg.Checker.SpeedtestURL, cfg.Checker.DownloadBytes,
		checker.WithGeoResolver(resolver),
		checker.WithSpeedtestFallbacks(cfg.Checker.SpeedtestFallbacks),
		checker.WithEchoURLs(cfg.Checker.EgressEchoURLs),
		checker.WithQualityEvaluator(&ipqualityAdapter{e: qualityEval}),
	)

	// --- v2 subsystems: shared eventbus, metrics, log buffer, entry listener.
	bus := eventbus.New()
	mtr := metrics.New(24) // 24-bucket traffic time-series.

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
	if cfg.Entry.Sticky.Enabled && cfg.Entry.Sticky.LeaseStorePath != "" {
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
	entrySvc := entry.New(entry.Config{
		BindAddress:         cfg.Entry.BindAddress,
		HTTPPort:            cfg.Entry.HTTPPort,
		SOCKSPort:           cfg.Entry.SOCKSPort,
		AllowLan:            cfg.Entry.AllowLan,
		EnableMultiPort:     cfg.Entry.EnableMultiPort,
		PortRangeStart:      cfg.Entry.PortRangeStart,
		PortRangeEnd:        cfg.Entry.PortRangeEnd,
		Strategy:            cfg.Strategy,
		MaxRetries:          cfg.MaxRetries,
		RetryDelayMs:        cfg.RetryDelayMs,
		UnhealthyThreshold:  cfg.UnhealthyThreshold,
		AutoBlacklist:       cfg.AutoBlacklist,
		AuthToken:           cfg.Entry.AuthToken,
		AllowPrivateTargets: cfg.Entry.AllowPrivateTargets,
		APIKeys:             toEntryAPIKeys(cfg.Entry.APIKeys),
		Rules:               toEntryRules(cfg.Entry.Rules),
		Sticky: entry.StickyConfig{
			Enabled:             cfg.Entry.Sticky.Enabled,
			TTLSeconds:          cfg.Entry.Sticky.TTLSeconds,
			LoadBalanceStrategy: cfg.Entry.Sticky.LoadBalanceStrategy,
			LeaseStorePath:      cfg.Entry.Sticky.LeaseStorePath,
		},
	}, storeNodeSource{st: st},
		entry.WithRecorder(mtr),
		entry.WithBlacklister(storeBlacklister{st: st}),
		entry.WithEventBus(bus),
		entry.WithLogger(appLog),
		entry.WithLeaseStore(leaseStore),
	)

	// Scheduler.
	// Lease-aware reaping: when sticky is enabled, hand the scheduler a live
	// per-egress-IP lease counter so reaperLoop retains expired nodes still
	// serving active sticky leases instead of yanking them out from under
	// live clients. When sticky is disabled the counter is nil and the reaper
	// falls back to store.DeleteStale unchanged. Gated on Enabled so an
	// operator who disabled sticky never pays the per-tick List+walk cost.
	var leaseLookup func(egressIP string) int64
	if cfg.Entry.Sticky.Enabled {
		leaseLookup = entrySvc.LeaseLoadStats().Count
	}
	sched := scheduler.New(mf, chk, st, scheduler.Config{
		FetchInterval:    cfg.FetchInterval(),
		CheckInterval:    cfg.CheckInterval(),
		RefreshOnStartup: cfg.RefreshOnStartup,
		NodeTTL:          time.Duration(cfg.Scheduler.NodeTTLS) * time.Second,
		ReaperInterval:   time.Duration(cfg.Scheduler.ReaperIntervalS) * time.Second,
	}, scheduler.WithEventBus(bus),
		scheduler.WithSourceStore(st),
		scheduler.WithSourceManager(mgr),
		scheduler.WithMetrics(mtr),
		scheduler.WithLogger(appLog),
		scheduler.WithLeaseLookup(leaseLookup))

	// API server. The per-IP rate limiter protecting the /distribute read
	// surface is constructed inside the api package via WithDistributeRateLimit
	// (the limiter type is unexported, so main cannot build it directly). The
	// sweeper that prunes idle buckets is started below once the server exists.
	srv := api.New(st, sched, cfg, *cfgPath,
		api.WithClashOptions(clash.Options{URLTestURL: cfg.Checker.SpeedtestURL}),
		api.WithAuth(authenticator),
		api.WithSubToken(cfg.Auth.SubToken),
		api.WithEventBus(bus),
		api.WithLogBuffer(logs),
		api.WithMetrics(mtr),
		api.WithEntry(entrySvc),
		api.WithKeyManager(entrySvc),
		api.WithChecker(chk),
		api.WithDistributeRateLimit(cfg.API.DistributeRate, cfg.API.DistributeBurst),
		// Share the live source.Manager + HTTP fetcher with the API so a Sources
		// admin-page create/update/delete can hot-rebuild the in-memory source set
		// (s.sourceMgr.Rebuild) and the scheduler's next FetchAll sees the change
		// without a restart. The same *source.Manager pointer is held by the
		// multiFetcher, so the API and scheduler observe one live set.
		api.WithSourceManager(mgr),
		api.WithSourceFetcher(fetcher),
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
			entrySvc.UpdateAPIKeys(toEntryAPIKeys(updated.Entry.APIKeys))
			entrySvc.UpdateRules(toEntryRules(updated.Entry.Rules))
			sched.UpdateConfig(scheduler.Config{
				FetchInterval:    updated.FetchInterval(),
				CheckInterval:    updated.CheckInterval(),
				RefreshOnStartup: updated.RefreshOnStartup,
				NodeTTL:          time.Duration(updated.Scheduler.NodeTTLS) * time.Second,
				ReaperInterval:   time.Duration(updated.Scheduler.ReaperIntervalS) * time.Second,
			})
			entrySvc.UpdateConfig(entry.Config{
				BindAddress:         updated.Entry.BindAddress,
				HTTPPort:            updated.Entry.HTTPPort,
				SOCKSPort:           updated.Entry.SOCKSPort,
				AllowLan:            updated.Entry.AllowLan,
				EnableMultiPort:     updated.Entry.EnableMultiPort,
				PortRangeStart:      updated.Entry.PortRangeStart,
				PortRangeEnd:        updated.Entry.PortRangeEnd,
				Strategy:            updated.Strategy,
				MaxRetries:          updated.MaxRetries,
				RetryDelayMs:        updated.RetryDelayMs,
				UnhealthyThreshold:  updated.UnhealthyThreshold,
				AutoBlacklist:       updated.AutoBlacklist,
				AuthToken:           updated.Entry.AuthToken,
				AllowPrivateTargets: updated.Entry.AllowPrivateTargets,
				APIKeys:             toEntryAPIKeys(updated.Entry.APIKeys),
				Rules:               toEntryRules(updated.Entry.Rules),
				Sticky: entry.StickyConfig{
					Enabled:             updated.Entry.Sticky.Enabled,
					TTLSeconds:          updated.Entry.Sticky.TTLSeconds,
					LoadBalanceStrategy: updated.Entry.Sticky.LoadBalanceStrategy,
					LeaseStorePath:      updated.Entry.Sticky.LeaseStorePath,
				},
			})
			if err := mgr.Rebuild(updated, fetcher); err != nil {
				appLog.Errorf("config save: source rebuild failed: %v", err)
				logs.Append("error", "source rebuild failed: "+err.Error())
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
				bus.Publish(eventbus.TrafficEvent(up, down, time.Now()))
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

// storeNodeSource adapts the store to the entry service's NodeSource interface,
// returning nodes that are both healthy (derived status) and enabled, and whose
// scheme/transport the entry forwarder can actually speak. Nodes whose
// transport is unsupported (e.g. vmess over grpc/h2) are filtered out so the
// selector never hands the client a node that would immediately fail.
type storeNodeSource struct{ st store.Store }

func (s storeNodeSource) HealthyNodes(ctx context.Context) ([]model.Proxy, error) {
	ps, err := s.st.List(ctx, store.Filter{Status: "healthy"})
	if err != nil {
		return nil, err
	}
	out := ps[:0]
	for _, p := range ps {
		if !p.Enabled {
			continue
		}
		if !forwardable(p) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// NodeByID returns the node with the given id when it is healthy + enabled and
// its scheme/transport is forwardable. A missing / disabled / unhealthy /
// unsupported node yields entry.ErrNoHealthy so the entry layer falls back to
// the default selection strategy rather than failing the connection. The
// forwardable check is the same one HealthyNodes applies so a rule's Target
// can never select a node the forwarder can't speak.
func (s storeNodeSource) NodeByID(ctx context.Context, id string) (model.Proxy, error) {
	p, err := s.st.Get(ctx, id)
	if err != nil {
		return model.Proxy{}, entry.ErrNoHealthy
	}
	if !p.Enabled || p.Status != model.StatusHealthy || !forwardable(p) {
		return model.Proxy{}, entry.ErrNoHealthy
	}
	return p, nil
}

// toEntryAPIKeys converts the config-layer API key list to the entry-layer
// type (the two are structurally identical; the entry package keeps its own
// type so it doesn't depend on the config package).
func toEntryAPIKeys(ks []config.APIKeyConfig) []entry.APIKey {
	out := make([]entry.APIKey, len(ks))
	for i, k := range ks {
		out[i] = entry.APIKey{Name: k.Name, Key: k.Key}
	}
	return out
}

// toEntryRules converts the config-layer rule list to the entry-layer type
// alias (entry.RuleConfig == config.RuleConfig via a type alias, so this is a
// straight copy).
func toEntryRules(rs []config.RuleConfig) []entry.RuleConfig {
	return append([]entry.RuleConfig(nil), rs...)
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
type storeBlacklister struct{ st store.Store }

func (b storeBlacklister) Blacklist(nodeID, reason string) error {
	p, err := b.st.Get(context.Background(), nodeID)
	if err != nil {
		return err
	}
	p.Status = model.StatusBlacklisted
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
	p, err := b.st.Get(context.Background(), nodeID)
	if err != nil {
		return err
	}
	if p.Status != model.StatusBlacklisted {
		return nil
	}
	p.Status = ""
	return b.st.Save(context.Background(), p)
}

// seedSources persists the configured sources into the store so the Sources
// admin page and per-source refresh (RefreshSource) can resolve them by id. It
// is idempotent: a source whose id already exists keeps its runtime state
// (lastRefresh / nodeCount / lastError); only missing sources are inserted.
func seedSources(st store.Store, cfg *config.Config) error {
	ctx := context.Background()
	existing, err := st.ListSources(ctx)
	if err != nil {
		return fmt.Errorf("list sources: %w", err)
	}
	seen := make(map[string]struct{}, len(existing))
	for _, s := range existing {
		seen[s.ID] = struct{}{}
	}
	for _, sc := range cfg.Sources {
		id := store.SourceID(sc.Name, sc.URL)
		if _, ok := seen[id]; ok {
			continue
		}
		src := store.Source{
			ID:              id,
			Name:            sc.Name,
			URL:             sc.URL,
			Type:            sc.Type,
			Enabled:         sc.Enabled,
			RefreshInterval: "6h",
		}
		if err := st.SaveSource(ctx, src); err != nil {
			return fmt.Errorf("seed source %q: %w", sc.Name, err)
		}
	}
	return nil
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
