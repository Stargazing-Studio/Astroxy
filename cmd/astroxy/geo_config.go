package main

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/download"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/logx"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

func buildGeoResolver(cfg *config.Config, logger *logx.Logger, transports ...http.RoundTripper) (geo.Resolver, func(), error) {
	stop := func() {}
	if !cfg.EnableGeoIP {
		logger.Infof("geo: disabled (enable_geoip=false)")
		return nil, stop, nil
	}
	policy, err := netguard.New(cfg.Outbound.FetchAllowedCIDRs)
	if err != nil {
		return nil, stop, err
	}
	transport, err := download.New(policy, cfg.Outbound.FetchProxy)
	if err != nil {
		return nil, stop, err
	}
	var lookupTransport http.RoundTripper = transport
	if len(transports) > 0 && transports[0] != nil {
		lookupTransport = transports[0]
	}
	opts := []geo.ResolverOption{geo.WithResolverClient(&http.Client{Transport: lookupTransport}), geo.WithResolverTimeout(time.Duration(cfg.Geo.TimeoutS) * time.Second)}
	if cfg.GeoIPDatabase == "ipinfo" || cfg.GeoIPDatabase == "ip2location" {
		r, err := geo.NewProviderResolver(cfg.GeoIPDatabase, opts...)
		logger.Infof("geo: using %s online resolver", cfg.GeoIPDatabase)
		return r, transport.CloseIdleConnections, err
	}
	var resolver geo.Resolver
	switch {
	case len(cfg.Geo.MMDBSources) > 0:
		multi := geo.NewMultiResolver()
		updater := geo.NewMMDBUpdater(cfg.Geo.MMDBDir, cfg.Geo.MMDBSources,
			parseGeoInterval(cfg.Geo.MMDBRefreshInterval), multi,
			geo.WithMMDBUserAgent(cfg.UserAgent),
			geo.WithMMDBClient(&http.Client{Transport: transport, Timeout: 90 * time.Second}),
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
		transport.CloseIdleConnections()
		if closer, ok := resolver.(io.Closer); ok {
			_ = closer.Close()
		}
	}, nil
}
