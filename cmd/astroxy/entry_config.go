package main

import (
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
)

// Shared by startup and live updates.
func entryRuntimeConfig(cfg *config.Config) entry.Config {
	return entry.Config{
		BindAddress:         cfg.Entry.BindAddress,
		HTTPPort:            cfg.Entry.HTTPPort,
		SOCKSPort:           cfg.Entry.SOCKSPort,
		AllowLan:            cfg.Entry.AllowLan,
		EnableMultiPort:     cfg.Entry.EnableMultiPort,
		PortRangeStart:      cfg.Entry.PortRangeStart,
		PortRangeEnd:        cfg.Entry.PortRangeEnd,
		Strategy:            cfg.Strategy,
		PreferredRegions:    cfg.PreferredRegions,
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
	}
}
