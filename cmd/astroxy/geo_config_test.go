package main

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
)

type geoTransport func(*http.Request) (*http.Response, error)

func (f geoTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGeoProviderConfigurationSelectsLookupService(t *testing.T) {
	for _, tc := range []struct{ provider, host, path, query, body string }{
		{"ipinfo", "ipinfo.io", "/203.0.113.10/json", "", `{"country":"DE"}`},
		{"ip2location", "api.ip2location.io", "/", "ip=203.0.113.10", `{"country_code":"DE","country_name":"Germany"}`},
		{"maxmind", "fallback.example", "/203.0.113.10", "", `{"countryCode":"DE","country":"Germany"}`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			previous := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = previous })
			calls := 0
			http.DefaultTransport = geoTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, tc.host, r.URL.Host)
				require.Equal(t, tc.path, r.URL.Path)
				require.Equal(t, tc.query, r.URL.RawQuery)
				require.Empty(t, r.Header.Get("Authorization"))
				_, hasDeadline := r.Context().Deadline()
				require.True(t, hasDeadline)
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
			})
			cfg := &config.Config{EnableGeoIP: true, GeoIPDatabase: tc.provider}
			cfg.ApplyDefaults()
			cfg.Geo.OnlineURL = "https://fallback.example/%s"
			cfg.Geo.MMDBPath = filepath.Join(t.TempDir(), "missing.mmdb")
			if tc.provider != "maxmind" {
				cfg.Geo.MMDBSources = []string{"https://unused.example/data.mmdb"}
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, config.Persist(cfg, path))
			loaded, err := config.Load(path)
			require.NoError(t, err)
			r, closeResolver, err := buildGeoResolver(loaded, nil)
			require.NoError(t, err)
			defer closeResolver()
			for range 2 {
				code, _, err := r.Country(context.Background(), "203.0.113.10")
				require.NoError(t, err)
				require.Equal(t, "DE", code)
			}
			require.Equal(t, 1, calls, "successful provider lookups share the cache")
		})
	}
}

func TestDisabledGeoDoesNotConstructProvider(t *testing.T) {
	cfg := &config.Config{GeoIPDatabase: "ipinfo", Geo: config.GeoConfig{MMDBSources: []string{"https://unused.example/file.mmdb"}}}
	r, closeResolver, err := buildGeoResolver(cfg, nil)
	require.NoError(t, err)
	require.Nil(t, r)
	closeResolver()
}
