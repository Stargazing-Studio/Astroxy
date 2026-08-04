// Package geo provides IP → country resolution. A Resolver interface is
// implemented by an optional mmdb-backed resolver (opened from a local
// MaxMind GeoLite2 / GeoIP2 database file) and an always-available online
// resolver hitting ip-api.com with an in-memory cache.
//
// No MMDB file is bundled (licensing). The MMDB resolver is opt-in: when the
// configured path is missing the constructor returns a clear error so the
// caller can fall back to the online resolver.
//
// The HTTP transport is injected so tests can stub it.
package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/geoip2-golang"
)

// Resolver maps an IP to its ISO country code and human-readable name.
type Resolver interface {
	Country(ctx context.Context, ip string) (code, name string, err error)
}

// httpResolver calls a JSON IP-info endpoint and caches the results in memory.
// It is the default resolver when no mmdb file is configured.
type httpResolver struct {
	url    string // format string with %s for the IP
	client *http.Client
	cache  map[string]result
	mu     sync.Mutex
}

// result is a cached resolution outcome.
type result struct {
	code, name string
	err        error
}

// ipAPIResponse models the ip-api.com /json/<ip> response.
type ipAPIResponse struct {
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`
	Status      string `json:"status"`
	Message     string `json:"message"`
}

// NewHTTPResolver returns an online resolver. The urlTemplate must contain a
// single %s which is replaced by the IP. A nil client uses http.DefaultClient.
func NewHTTPResolver(urlTemplate string, timeout time.Duration, client *http.Client) Resolver {
	if client == nil {
		client = http.DefaultClient
	}
	if timeout > 0 {
		client = &http.Client{Timeout: timeout, Transport: client.Transport}
	}
	return &httpResolver{
		url:    urlTemplate,
		client: client,
		cache:  make(map[string]result),
	}
}

// Country resolves the IP via the configured endpoint, caching the result.
func (r *httpResolver) Country(ctx context.Context, ip string) (string, string, error) {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return "", "", fmt.Errorf("empty ip")
	}
	r.mu.Lock()
	if cached, ok := r.cache[ip]; ok {
		r.mu.Unlock()
		return cached.code, cached.name, cached.err
	}
	r.mu.Unlock()

	code, name, err := r.fetch(ctx, ip)
	r.mu.Lock()
	r.cache[ip] = result{code, name, err}
	r.mu.Unlock()
	return code, name, err
}

// fetch performs a single uncached resolution.
func (r *httpResolver) fetch(ctx context.Context, ip string) (string, string, error) {
	url := strings.Replace(r.url, "%s", ip, 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("geo http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", err
	}
	var api ipAPIResponse
	if err := json.Unmarshal(body, &api); err != nil {
		return "", "", fmt.Errorf("geo decode: %w", err)
	}
	if api.Status == "fail" {
		return "", "", fmt.Errorf("geo api: %s", api.Message)
	}
	return strings.ToUpper(api.CountryCode), api.Country, nil
}

// mmdbResolver is an offline resolver backed by a MaxMind GeoLite2 / GeoIP2
// database file. The reader is goroutine-safe and is closed on Close.
type mmdbResolver struct {
	reader *geoip2.Reader
}

// NewMMDBResolver opens the MaxMind database at path and returns an offline
// resolver. It returns an error when the file is missing or not a valid MMDB;
// callers should fall back to the online resolver when this fails.
func NewMMDBResolver(path string) (Resolver, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("mmdb not configured: empty path")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("mmdb not found: %s: %w", path, err)
	}
	db, err := geoip2.Open(path)
	if err != nil {
		return nil, fmt.Errorf("mmdb open %s: %w", path, err)
	}
	return &mmdbResolver{reader: db}, nil
}

// Country resolves the IP using the MaxMind database. It accepts IPv4 / IPv6
// literals; hostnames must be resolved upstream.
func (r *mmdbResolver) Country(_ context.Context, ip string) (string, string, error) {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return "", "", fmt.Errorf("not an ip: %s", ip)
	}
	c, err := r.reader.Country(parsed)
	if err != nil {
		return "", "", err
	}
	code := strings.ToUpper(c.Country.IsoCode)
	if code == "" {
		return "", "", fmt.Errorf("no country for %s", ip)
	}
	return code, c.Country.Names["en"], nil
}

// Close releases the MMDB file handle.
func (r *mmdbResolver) Close() error {
	if r.reader == nil {
		return nil
	}
	return r.reader.Close()
}

// compile-time interface checks.
var (
	_ Resolver = (*httpResolver)(nil)
	_ Resolver = (*mmdbResolver)(nil)
)
