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
	"sync/atomic"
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

	// inflift serializes concurrent lookups for the same IP so 50 checker
	// goroutines probing one egress IP do not fan out into 50 ip-api calls
	// (which would blow the free-tier rate limit). Each IP gets its own lock.
	inflight map[string]*sync.Mutex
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

// ipAPIResponse models the ip-api.com /json/<ip> response.
type ipAPIResponse struct {
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`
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
		inflight: make(map[string]*sync.Mutex),
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

// ipLock returns the per-IP mutex used to single-flight concurrent lookups. Each
// lookup that creates an entry is responsible for removing it via ipUnlock once
// no waiters remain, so the inflight map does not grow unboundedly over the
// process lifetime (one entry per ever-queried IP is a memory leak).
func (r *httpResolver) ipLock(ip string) *sync.Mutex {
	r.ifMu.Lock()
	defer r.ifMu.Unlock()
	m, ok := r.inflight[ip]
	if !ok {
		m = &sync.Mutex{}
		r.inflight[ip] = m
	}
	return m
}

// ipUnlock removes the per-IP mutex from the inflight map once the last goroutine
// holding it is done. It only deletes the entry when the stored mutex is still
// the one the caller holds (another goroutine may have already swapped in a new
// one); and only when TryLock succeeds (no other goroutine is waiting on it). A
// waiter still blocked on Lock() means a follower will re-enter the gate and
// recreate its own entry, so we leave the current one in place for them.
func (r *httpResolver) ipUnlock(ip string, m *sync.Mutex) {
	// If we cannot acquire the lock uncontended, another goroutine is waiting
	// on it; leave the entry so the follower re-checks the cache under the gate.
	if !m.TryLock() {
		return
	}
	m.Unlock()
	r.ifMu.Lock()
	defer r.ifMu.Unlock()
	if cur, ok := r.inflight[ip]; ok && cur == m {
		delete(r.inflight, ip)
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

	// Single-flight: only the first goroutine for this IP does the fetch; the
	// rest wait, then read whatever it cached.
	mu := r.ipLock(ip)
	mu.Lock()

	// Re-check under the gate: the leader may have populated the cache while
	// we were queued.
	r.mu.Lock()
	if e, ok := r.cache[ip]; ok && time.Since(e.stamp) < r.ttl {
		r.mu.Unlock()
		mu.Unlock()
		r.ipUnlock(ip, mu)
		return e.code, e.name, e.err
	}
	r.mu.Unlock()

	code, name, err := r.fetch(ctx, ip)
	if err == nil {
		r.mu.Lock()
		r.cache[ip] = entry{result: result{code, name, nil}, stamp: time.Now()}
		r.mu.Unlock()
	}
	// Release the per-IP lock, then clean up the inflight entry. The cleanup
	// must happen AFTER the unlock so ipUnlock's TryLock sees a free lock (no
	// waiter). When a follower is still queued on the lock, TryLock fails and
	// the entry is left in place for the follower's own cache re-check.
	mu.Unlock()
	r.ipUnlock(ip, mu)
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

// multiResolver queries several Resolvers in priority order and returns the
// first successful, valid result. It is the offline GeoIP strategy: each source
// has different coverage and blind spots (MaxMind misses some cloud ranges,
// community CN-optimized DBs carry ASN labels that isISOCountryCode rejects),
// so federating covers gaps no single source handles.
//
// The set of underlying resolvers can be swapped at runtime via Replace to
// support hot-reloading refreshed MMDB files without restarting the process.
// The active list is stored in an atomic pointer so Country readers never hold
// a lock while calling the underlying resolvers. Old lists are closed after a
// grace period (deferredCloseDelay) so any in-flight Country call that loaded
// the old pointer finishes before its resolvers are closed.
type multiResolver struct {
	list atomic.Pointer[[]Resolver]
}

// deferredCloseDelay is how long Replace waits before closing the superseded
// resolver list. It must exceed the worst-case Country call duration so an
// in-flight reader that loaded the old pointer is never closed mid-call. 30s
// is generous: MMDB lookups are sub-millisecond; the gap only needs to cover
// slow disk I/O or a briefly stalled goroutine. It is a var so tests can
// shorten it.
var deferredCloseDelay = 30 * time.Second

// NewMultiResolver builds a federating resolver over the given resolvers (first
// = highest priority). Resolvers with a Close method are closed on Replace /
// Close.
func NewMultiResolver(resolvers ...Resolver) *multiResolver {
	m := &multiResolver{}
	m.list.Store(&resolvers)
	return m
}

// Replace atomically swaps the underlying resolvers, closing the old ones that
// implement io.Closer after a grace period. It is safe to call while Country
// lookups are in flight: Country loads the list pointer atomically, so a reader
// that already has the old list keeps using it undisturbed; the old list is
// closed only after deferredCloseDelay.
func (r *multiResolver) Replace(resolvers []Resolver) {
	old := r.list.Swap(&resolvers)
	if old == nil {
		return
	}
	deferCloseList(*old)
}

// SourceCount returns the number of federated sources currently active.
func (r *multiResolver) SourceCount() int {
	p := r.list.Load()
	if p == nil {
		return 0
	}
	return len(*p)
}

// Country returns the first source's valid result; later sources see the IP
// only when earlier ones returned an error or a non-country code.
func (r *multiResolver) Country(ctx context.Context, ip string) (string, string, error) {
	p := r.list.Load()
	if p == nil {
		return "", "", fmt.Errorf("no geo source configured")
	}
	list := *p
	var firstErr error
	for _, r := range list {
		code, name, err := r.Country(ctx, ip)
		if err == nil && code != "" {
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

// Close releases all underlying resolvers that implement io.Closer. It swaps in
// a nil list so any concurrent Country call that already loaded the old list
// keeps running; the old list is closed immediately since Close is only called
// at shutdown.
func (r *multiResolver) Close() error {
	old := r.list.Swap(nil)
	if old == nil {
		return nil
	}
	return closeAll(*old)
}

// deferCloseList spawns a goroutine that closes every resolver in list after
// deferredCloseDelay. This gives in-flight Country calls that loaded the old
// list pointer time to finish before their resolvers' file handles are closed.
func deferCloseList(list []Resolver) {
	go func() {
		time.Sleep(deferredCloseDelay)
		_ = closeAll(list)
	}()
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
