package main

import (
	"context"
	"io"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
)

func buildGeoResolver(cfg *config.Config, logger *logx.Logger) (geo.Resolver, func(), error) {
	stop := func() {}
	if !cfg.EnableGeoIP {
		logger.Infof("geo: disabled (enable_geoip=false)")
		return nil, stop, nil
	}
	opts := []geo.ResolverOption{geo.WithResolverTimeout(time.Duration(cfg.Geo.TimeoutS) * time.Second)}
	if cfg.GeoIPDatabase == "ipinfo" || cfg.GeoIPDatabase == "ip2location" {
		r, err := geo.NewProviderResolver(cfg.GeoIPDatabase, opts...)
		logger.Infof("geo: using %s online resolver", cfg.GeoIPDatabase)
		return r, stop, err
	}
	var resolver geo.Resolver
	switch {
	case len(cfg.Geo.MMDBSources) > 0:
		multi := geo.NewMultiResolver()
		updater := geo.NewMMDBUpdater(cfg.Geo.MMDBDir, cfg.Geo.MMDBSources,
			parseGeoInterval(cfg.Geo.MMDBRefreshInterval), multi,
			geo.WithMMDBUserAgent(cfg.UserAgent),
			geo.WithMMDBLogger(func(format string, args ...any) { logger.Infof("geo: "+format, args...) }),
		)
		updater.InitialBuild()
		logger.Infof("geo: loaded %d local databases; refreshing %d sources", multi.SourceCount(), len(cfg.Geo.MMDBSources))
		ctx, cancel := context.WithCancel(context.Background())
		go updater.Start(ctx)
		resolver = multi
		stop = func() { cancel(); updater.Stop() }
	case cfg.Geo.MMDBPath != "":
		r, err := geo.NewMMDBResolver(cfg.Geo.MMDBPath)
		if err != nil {
			logger.Warnf("geo: MMDB unavailable (%v); using configured online fallback", err)
		} else {
			resolver = r
			logger.Infof("geo: using local MMDB")
		}
	}
	if resolver == nil {
		resolver = geo.NewHTTPResolver(cfg.Geo.OnlineURL, opts...)
		logger.Infof("geo: using configured online fallback")
	}
	return resolver, func() {
		stop()
		if closer, ok := resolver.(io.Closer); ok {
			_ = closer.Close()
		}
	}, nil
}
