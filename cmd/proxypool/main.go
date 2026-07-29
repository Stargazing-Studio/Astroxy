// Package main is the minimal ProxyPool entrypoint. It loads configuration and
// prints a version banner. It intentionally imports every core package so that
// `go build ./...` exercises the full dependency graph; the API, scheduler and
// Clash generator are wired by other agents.
package main

import (
	"fmt"
	"os"

	"github.com/proxypool/proxypool/internal/checker"
	"github.com/proxypool/proxypool/internal/config"
	"github.com/proxypool/proxypool/internal/geo"
	"github.com/proxypool/proxypool/internal/model"
	"github.com/proxypool/proxypool/internal/source"
	"github.com/proxypool/proxypool/internal/store"
)

// version is the build identifier printed by --version / startup banner.
const version = "0.1.0-dev"

// run is the entrypoint; split out for testability and so main stays tiny.
func run(args []string) int {
	cfgPath := "configs/config.yaml"
	if len(args) > 1 {
		cfgPath = args[1]
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		return 1
	}
	fmt.Printf("ProxyPool %s — config loaded: %d sources, api=%s\n",
		version, len(cfg.Sources), cfg.API.Addr)

	// Construct the core components so their packages are referenced and the
	// build covers the whole graph. None of these are started yet.
	_ = source.NewManager
	_ = store.NewMemStore
	_ = checker.New
	_ = geo.NewHTTPResolver
	_ = model.ProxyID

	fmt.Println("core packages initialized (no workers started yet)")
	return 0
}

func main() {
	os.Exit(run(os.Args))
}
