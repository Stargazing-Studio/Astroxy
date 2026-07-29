// Package main is the ProxyPool entrypoint. It loads configuration, opens the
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

	"github.com/proxypool/proxypool/internal/api"
	"github.com/proxypool/proxypool/internal/checker"
	"github.com/proxypool/proxypool/internal/clash"
	"github.com/proxypool/proxypool/internal/config"
	"github.com/proxypool/proxypool/internal/geo"
	"github.com/proxypool/proxypool/internal/model"
	"github.com/proxypool/proxypool/internal/scheduler"
	"github.com/proxypool/proxypool/internal/source"
	"github.com/proxypool/proxypool/internal/store"
	"github.com/proxypool/proxypool/internal/web"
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
		all = append(all, raws...)
	}
	return all, nil
}

// run is the entrypoint; split out for testability.
func run(args []string) int {
	fs := flag.NewFlagSet("proxypool", flag.ContinueOnError)
	cfgPath := fs.String("config", "configs/config.yaml", "path to config file")
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Printf("ProxyPool %s\n", version)
		return 0
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		return 1
	}
	fmt.Printf("ProxyPool %s — %d sources, api=%s\n", version, len(cfg.Sources), cfg.API.Addr)

	// Store.
	st, err := store.NewBoltStore(cfg.Store.Path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open store: %v\n", err)
		return 1
	}
	defer st.Close()

	// Geo resolver (online fallback; an mmdb path returns an error in this
	// build, so we always fall back to the online resolver).
	resolver := geo.NewHTTPResolver(cfg.Geo.OnlineURL, time.Duration(cfg.Geo.TimeoutS)*time.Second, nil)
	_ = resolver // used by the checker below

	// Sources.
	fetcher := &source.HTTPFetcher{Client: http.DefaultClient, UserAgent: cfg.UserAgent}
	mgr, err := source.NewManager(cfg, fetcher)
	if err != nil {
		fmt.Fprintf(os.Stderr, "source manager: %v\n", err)
		return 1
	}
	mf := &multiFetcher{sources: mgr.Sources()}

	// Checker.
	chk := checker.New(cfg.Checker.Concurrency, cfg.Checker.TimeoutS,
		cfg.Checker.SpeedtestURL, cfg.Checker.DownloadBytes,
		checker.WithGeoResolver(resolver))

	// Scheduler.
	sched := scheduler.New(mf, chk, st, scheduler.Config{
		FetchInterval: cfg.FetchInterval(),
		CheckInterval: cfg.CheckInterval(),
	})

	// API server.
	srv := api.New(st, sched, cfg, *cfgPath,
		api.WithClashOptions(clash.Options{URLTestURL: cfg.Checker.SpeedtestURL}),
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

	// Start the scheduler loops.
	go func() {
		if err := sched.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("scheduler: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down…")
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutCtx)
	wg.Wait()
	return 0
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
