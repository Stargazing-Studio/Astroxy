// Package geo resolves IP countries from local MMDBs or cached online lookups.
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

// httpResolver calls a JSON IP-info endpoint and caches successful results in
// memory for a short TTL. Failures are NOT cached: rate-limited (429) or
// transient HTTP errors must be retried on the next lookup, otherwise a single
// bad response would permanently blank a node's country for the process
// lifetime (ip-api.com free tier throttles hard under concurrent checks).
type httpResolver struct {
	url    string // format string with %s for the IP
	client *http.Client
	cache  map[string]entry
	mu     sync.Mutex
	ttl    time.Duration

	inflight map[string]*lookupGate
	ifMu     sync.Mutex
}

// entry is a cached resolution outcome with the wall-clock time it was stored.
// result.err == nil marks a success; failures are never cached.
type entry struct {
	result
	stamp time.Time
}

// result is a cached resolution outcome.
type result struct {
	code, name string
	err        error
}

// Country fields used by ip-api, IPinfo and IP2Location.io.
type ipAPIResponse struct {
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`
	ISOCode     string `json:"country_code"`
	CountryName string `json:"country_name"`
	Status      string `json:"status"`
	Message     string `json:"message"`
}

// ResolverOption configures an HTTPResolver.
type ResolverOption func(*httpResolver)

// WithResolverTimeout sets the HTTP client timeout. A non-positive value leaves
// the client without a timeout (the default). The timeout is applied by wrapping
// the configured client's Transport in a new *http.Client, so the default
// http.DefaultClient is never mutated.
func WithResolverTimeout(d time.Duration) ResolverOption {
	return func(r *httpResolver) {
		if d > 0 {
			r.client = &http.Client{Timeout: d, Transport: r.client.Transport}
		}
	}
}

// WithResolverClient sets a custom *http.Client. A nil client is ignored, so the
// default http.DefaultClient is used.
func WithResolverClient(c *http.Client) ResolverOption {
	return func(r *httpResolver) {
		if c != nil {
			r.client = c
		}
	}
}

// WithResolverCacheTTL sets the success-cache TTL. A non-positive value leaves
// the default 10-minute TTL in place.
func WithResolverCacheTTL(d time.Duration) ResolverOption {
	return func(r *httpResolver) {
		if d > 0 {
			r.ttl = d
		}
	}
}

// NewHTTPResolver returns an online resolver. The urlTemplate must contain a
// single %s which is replaced by the IP. Options override defaults: timeout 0
// (no timeout), client http.DefaultClient, cacheTTL 10 minutes. Successful
// lookups are cached for the configured TTL.
func NewHTTPResolver(urlTemplate string, opts ...ResolverOption) Resolver {
	r := &httpResolver{
		url:      urlTemplate,
		client:   http.DefaultClient,
		cache:    make(map[string]entry),
		ttl:      10 * time.Minute,
		inflight: make(map[string]*lookupGate),
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

func NewProviderResolver(provider string, opts ...ResolverOption) (Resolver, error) {
	switch provider {
	case "ipinfo":
		return NewHTTPResolver("https://ipinfo.io/%s/json", opts...), nil
	case "ip2location":
		return NewHTTPResolver("https://api.ip2location.io/?ip=%s", opts...), nil
	default:
		return nil, fmt.Errorf("unknown online GeoIP provider %q", provider)
	}
}

type lookupGate struct {
	slot chan struct{}
	refs int
}

func (r *httpResolver) acquireIP(ctx context.Context, ip string) (func(), error) {
	r.ifMu.Lock()
	gate := r.inflight[ip]
	if gate == nil {
		gate = &lookupGate{slot: make(chan struct{}, 1)}
		r.inflight[ip] = gate
	}
	gate.refs++
	r.ifMu.Unlock()
	releaseRef := func() {
		r.ifMu.Lock()
		gate.refs--
		if gate.refs == 0 {
			delete(r.inflight, ip)
		}
		r.ifMu.Unlock()
	}
	select {
	case gate.slot <- struct{}{}:
		return func() {
			<-gate.slot
			releaseRef()
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}

// Country resolves the IP via the configured endpoint, caching successful
// results for the configured TTL. Errors are never cached so a transient
// rate-limit or network blip is retried on the next call. Concurrent lookups
// for the same IP are single-flighted to protect the upstream rate limit, and
// the per-IP gate is cleaned up once no goroutine is waiting on it so the
// inflight map does not leak memory.
func (r *httpResolver) Country(ctx context.Context, ip string) (string, string, error) {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return "", "", fmt.Errorf("empty ip")
	}
	// Fast path: a fresh cached success serves without locking the per-IP gate.
	r.mu.Lock()
	if e, ok := r.cache[ip]; ok && time.Since(e.stamp) < r.ttl {
		r.mu.Unlock()
		return e.code, e.name, e.err
	}
	r.mu.Unlock()

	release, err := r.acquireIP(ctx, ip)
	if err != nil {
		return "", "", err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	r.mu.Lock()
	if e, ok := r.cache[ip]; ok && time.Since(e.stamp) < r.ttl {
		r.mu.Unlock()
		return e.code, e.name, e.err
	}
	r.mu.Unlock()

	code, name, err := r.fetch(ctx, ip)
	if err == nil {
		r.mu.Lock()
		r.cache[ip] = entry{result: result{code, name, nil}, stamp: time.Now()}
		r.mu.Unlock()
	}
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
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("geo http %d", resp.StatusCode)
	}
	const maxResponseBytes = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return "", "", err
	}
	if len(body) > maxResponseBytes {
		return "", "", fmt.Errorf("geo response exceeds 1 MiB")
	}
	var api ipAPIResponse
	if err := json.Unmarshal(body, &api); err != nil {
		return "", "", fmt.Errorf("geo decode: %w", err)
	}
	if api.Status == "fail" {
		return "", "", fmt.Errorf("geo api: %s", api.Message)
	}
	code, name := api.CountryCode, api.Country
	if code == "" {
		code = api.ISOCode
		if api.CountryName != "" {
			name = api.CountryName
		}
	}
	if code == "" && isISOCountryCode(strings.ToUpper(api.Country)) {
		code, name = api.Country, ""
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if !isISOCountryCode(code) {
		return "", "", fmt.Errorf("geo response has no valid country code")
	}
	return code, name, nil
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
		if db != nil {
			_ = db.Close()
		}
		return nil, fmt.Errorf("mmdb open %s: %w", path, err)
	}
	return &mmdbResolver{reader: db}, nil
}

// Country resolves the IP using the MaxMind database. It accepts IPv4 / IPv6
// literals; hostnames must be resolved upstream.
//
// Some community MMDBs (e.g. Loyalsoldier) store ASN-style labels like "GOOGLE"
// or "CLOUDFLARE" in the country IsoCode field rather than ISO-3166 codes.
// Such non-country results are rejected so a federating caller can fall through
// to the next source.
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
	if !isISOCountryCode(code) {
		return "", "", fmt.Errorf("no country for %s", ip)
	}
	return code, c.Country.Names["en"], nil
}

// isISOCountryCode reports whether s is a 2-letter A-Z country code. It rejects
// the ASN-style labels (GOOGLE, CLOUDFLARE, …) some community MMDBs emit.
func isISOCountryCode(s string) bool {
	if len(s) != 2 {
		return false
	}
	for _, b := range s {
		if b < 'A' || b > 'Z' {
			return false
		}
	}
	return true
}

// Close releases the MMDB file handle.
func (r *mmdbResolver) Close() error {
	if r.reader == nil {
		return nil
	}
	return r.reader.Close()
}

// --- Multi-source federation ----------------------------------------------

// Lookups hold the read lock until their database reader is no longer in use.
type multiResolver struct {
	mu     sync.RWMutex
	list   []Resolver
	closed bool
}

func NewMultiResolver(resolvers ...Resolver) *multiResolver {
	return &multiResolver{list: append([]Resolver(nil), resolvers...)}
}

func (r *multiResolver) Replace(resolvers []Resolver) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = closeAll(resolvers)
		return
	}
	old := r.list
	r.list = append([]Resolver(nil), resolvers...)
	_ = closeAll(old)
	r.mu.Unlock()
}

func (r *multiResolver) SourceCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.list)
}

func (r *multiResolver) Country(ctx context.Context, ip string) (string, string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var firstErr error
	for _, source := range r.list {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		code, name, err := source.Country(ctx, ip)
		if err == nil && isISOCountryCode(code) {
			return code, name, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("no geo source resolved %s", ip)
	}
	return "", "", firstErr
}

func (r *multiResolver) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	old := r.list
	r.list = nil
	return closeAll(old)
}

// closeAll closes every resolver in the slice that implements io.Closer,
// ignoring nil entries.
func closeAll(list []Resolver) error {
	var firstErr error
	for _, r := range list {
		if c, ok := r.(interface{ Close() error }); ok {
			if err := c.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// compile-time interface checks.
var (
	_ Resolver = (*httpResolver)(nil)
	_ Resolver = (*mmdbResolver)(nil)
	_ Resolver = (*multiResolver)(nil)
)
