// Package main is the Astroxy entrypoint. It loads configuration, opens the
// store, builds the geo resolver, source manager, checker and scheduler, wires
// the REST+WS API, embeds the SPA, and serves on the configured address with
// graceful shutdown on SIGINT/SIGTERM.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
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
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/web"
)

// version is the build identifier printed by --version / startup banner.
var version = "0.1.0-dev"

// multiFetcher aggregates RawProxy results from every enabled source. It is the
// scheduler.Fetcher adapter over the source manager.
type multiFetcher struct {
	sources []source.Source
}

func (m *multiFetcher) FetchAll(ctx context.Context) ([]model.RawProxy, error) {
	var all []model.RawProxy
	for _, s := range m.sources {
		raws, err := s.Fetch(ctx)
		if err != nil {
			log.Printf("source %s: %v", s.Name(), err)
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
	fmt.Printf("Astroxy %s — mode=%s, %d sources, api=%s\n", version, cfg.Mode, len(cfg.Sources), cfg.API.Addr)

	// Store.
	st, err := store.NewBoltStore(cfg.Store.Path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open store: %v\n", err)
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
				log.Printf("geo: "+format, args...)
			}),
		)
		updater.InitialBuild() // populate from any already-downloaded MMDBs
		if multi.SourceCount() == 0 {
			log.Printf("geo: no local MMDB yet; downloading %d sources in background", len(cfg.Geo.MMDBSources))
		} else {
			log.Printf("geo: federated %d MMDB source(s) from disk; refreshing in background", multi.SourceCount())
		}
		geoCtx, geoCancel := context.WithCancel(context.Background())
		go updater.Start(geoCtx)
		defer func() { geoCancel(); updater.Stop() }()
		resolver = multi
	} else if cfg.Geo.MMDBPath != "" {
		if r, err := geo.NewMMDBResolver(cfg.Geo.MMDBPath); err == nil {
			resolver = r
			log.Printf("geo: using MMDB resolver (%s)", cfg.Geo.MMDBPath)
		} else {
			log.Printf("geo: MMDB %s unavailable (%v), falling back to online resolver", cfg.Geo.MMDBPath, err)
		}
	}
	if resolver == nil {
		resolver = geo.NewHTTPResolver(cfg.Geo.OnlineURL, time.Duration(cfg.Geo.TimeoutS)*time.Second, nil)
		log.Printf("geo: using online resolver (%s)", cfg.Geo.OnlineURL)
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
			log.Printf("ipquality: "+format, args...)
		}),
	)
	qualityUpdater.InitialBuild()
	if qualityEval.Enabled() {
		log.Printf("ipquality: evaluator ready (asn+vpn+tor+ip2 from disk); refreshing in background")
	} else {
		log.Printf("ipquality: no local DBs yet; downloading in background")
	}
	qualityCtx, qualityCancel := context.WithCancel(context.Background())
	go qualityUpdater.Start(qualityCtx)
	defer func() { qualityCancel(); qualityUpdater.Stop() }()

	// Sources.
	fetcher := &source.HTTPFetcher{Client: http.DefaultClient, UserAgent: cfg.UserAgent}
	mgr, err := source.NewManager(cfg, fetcher)
	if err != nil {
		fmt.Fprintf(os.Stderr, "source manager: %v\n", err)
		return 1
	}
	mf := &multiFetcher{sources: mgr.Sources()}

	// Seed configured sources into the store so the Sources admin page and
	// per-source refresh (RefreshSource) can resolve them by id. Idempotent:
	// existing records (matched by SourceID) keep their runtime state.
	if err := seedSources(st, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "seed sources: %v\n", err)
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
	logs := logbuf.New(logbuf.DefaultCapacity)

	// Bridge bus log events into the log buffer so /api/logs surfaces runtime
	// messages (fetch/check failures emitted by the scheduler).
	go bridgeLogs(bus, logs)

	// Authenticator: cfg.Auth.Password defaults to "admin" in config.ApplyDefaults,
	// so protected routes always require a login unless the password is empty
	// (explicitly set to "" in config disables auth).
	var authenticator *auth.Authenticator
	if cfg.Auth.Password != "" {
		authenticator = auth.New(cfg.Auth.Password)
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
	}, storeNodeSource{st: st},
		entry.WithRecorder(mtr),
		entry.WithBlacklister(storeBlacklister{st: st}),
	)

	// Scheduler.
	sched := scheduler.New(mf, chk, st, scheduler.Config{
		FetchInterval:    cfg.FetchInterval(),
		CheckInterval:    cfg.CheckInterval(),
		RefreshOnStartup: cfg.RefreshOnStartup,
	}, scheduler.WithEventBus(bus),
		scheduler.WithSourceStore(st),
		scheduler.WithSourceManager(mgr),
		scheduler.WithMetrics(mtr))

	// API server.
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
		// Push live config updates (API keys + routing rules) into the entry
		// service. A config save may add/remove per-client keys or change the
		// routing rule set; both are hot-swapped without restarting the
		// listener. Listener-level changes (ports/bind) still need a reload.
		api.WithConfigSaveHook(func(updated *config.Config) error {
			entrySvc.UpdateAPIKeys(toEntryAPIKeys(updated.Entry.APIKeys))
			entrySvc.UpdateRules(toEntryRules(updated.Entry.Rules))
			return nil
		}),
	)
	router := chi.NewRouter()
	router.Mount("/", srv.APIRouter())
	mountSPA(router, web.FS())

	httpServer := &http.Server{
		Addr:    cfg.API.Addr,
		Handler: router,
	}

	// Graceful shutdown on SIGINT/SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Printf("api listening on %s", cfg.API.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("http server: %v", err)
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
			log.Printf("scheduler: %v", err)
		}
	}()

	// Start the entry listeners (no-op when disabled). In distributor mode the
	// entry listener is never started — the instance only distributes nodes.
	// Tracked in wg so graceful shutdown waits for Stop() to close the
	// listeners + drain in-flight connection handlers before the process exits.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if cfg.Mode == "distributor" {
			log.Printf("entry: skipped (distributor mode)")
			return
		}
		if err := entrySvc.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("entry: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down…")
	// Stop the entry listener explicitly: Start does not block on ctx (it opens
	// the listeners and returns, serving in background goroutines tracked by the
	// service's own wg), so without Stop() those goroutines would leak and the
	// listening sockets would stay open until process exit. Stop() closes both
	// listeners and waits for in-flight handlers to finish. In distributor mode
	// Start was a no-op, so Stop is a no-op too.
	entrySvc.Stop()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutCtx)
	wg.Wait()
	return 0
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

// mountSPA wires the embedded SPA as the catch-all for non-/api paths.
func mountSPA(r *chi.Mux, assets fs.FS) {
	r.NotFound(api.SPAHandler(assets).ServeHTTP)
}

func main() {
	os.Exit(run(os.Args[1:]))
}

// Ensure the web import is exercised even if mounting is refactored.
var _ = web.FS
