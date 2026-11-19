package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Stargazing-Studio/Astroxy/internal/probe"
	"gopkg.in/yaml.v3"
)

func runProbe(args []string) int {
	flags := flag.NewFlagSet("astroxy probe", flag.ContinueOnError)
	path := flags.String("config", "probe.yaml", "probe configuration downloaded from the controller")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	data, err := os.ReadFile(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var cfg probe.WorkerConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if value := os.Getenv("ASTROXY_PROBE_TOKEN"); value != "" {
		cfg.Token = value
	}
	worker, err := probe.NewWorker(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	worker.Logf = log.Printf
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("probe %s connecting to %s", cfg.ID, cfg.Controller)
	if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
