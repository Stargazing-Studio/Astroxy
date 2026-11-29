// Package source defines pluggable proxy fetch sources and a Manager that
// builds them from config. Each source adapter implements the Source interface
// and turns raw remote content (text, YAML, base64, JSON) into a slice of
// model.RawProxy:
//   - ListParser: a plain text list of share-link URIs / "host:port" lines.
//   - ClashYAML: a Clash/Mihomo subscription YAML (http/socks5/ss/vmess/trojan
//     anytls/hy2/tuic/vless + ws/grpc/tls/reality transports).
//   - V2Base64: a v2ray base64 subscription (one URI per line, base64-encoded).
//   - GeoNode: a JSON API source (geonode.com free-proxy endpoint).
//
// The pipeline is: source adapter → []model.RawProxy, then the scheduler's
// rawToProxy converts each RawProxy into an unchecked model.Proxy (Alive=false)
// and the checker enriches it (liveness / speed / anonymity / country /
// IP-quality). This package only parses; it does no probing and writes nothing
// to the store.
//
// All HTTP I/O is performed through the Fetcher interface so tests can inject
// canned responses without touching the network.
package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// ErrNoFetcher is returned by a source adapter when its Fetcher dependency is nil.
var ErrNoFetcher = errors.New("no fetcher configured")

// defaultSourceTimeout bounds a single source fetch when its configured
// TimeoutS is unset. config.ApplyDefaults seeds 30s for configured sources; a
// zero-valued config (tests) or a store-only source falls back to this value.
const defaultSourceTimeout = 30 * time.Second

// roundBudgetOverhead is added to the sum of per-source timeouts to form the
// whole-round deadline, absorbing scheduling jitter between per-source deadlines.
const roundBudgetOverhead = 5 * time.Second

// timeoutFetcher wraps a Fetcher with a per-source deadline so a source that
// accepts a connection and then stalls forever cannot block the whole fetch
// round. The derived context bounds connect, response-header and body-read time:
// the shared *http.Client has no Timeout of its own, and the adapter's body read
// runs under this context, so a stalled body is aborted as well.
type timeoutFetcher struct {
	inner   Fetcher
	timeout time.Duration
}

func (t timeoutFetcher) Fetch(ctx context.Context, url string) ([]byte, error) {
	if t.timeout <= 0 {
		return t.inner.Fetch(ctx, url)
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	return t.inner.Fetch(ctx, url)
}

// sourceTimeout converts a configured TimeoutS (seconds) to a duration, falling
// back to defaultSourceTimeout when unset or non-positive.
func sourceTimeout(timeoutS int) time.Duration {
	if timeoutS <= 0 {
		return defaultSourceTimeout
	}
	return time.Duration(timeoutS) * time.Second
}

// errTooManyRedirects is returned by the safe HTTP fetchers' CheckRedirect
// hook when a redirect chain exceeds 10 hops.
var errTooManyRedirects = errors.New("stopped after 10 redirects")

// Fetcher abstracts the HTTP client used by sources. The default implementation
// is *http.Client; tests pass a stub returning pre-baked bodies.
type Fetcher interface {
	Fetch(ctx context.Context, url string) ([]byte, error)
}

// maxSourceBodyBytes caps the size of a fetched source body. Sources are
// subscription text/YAML/JSON — modest in size (tens of KB to a few MB even
// for very large pools) — but the fetch endpoint accepts an arbitrary remote
// URL, so we cap it well above any realistic subscription while preventing a
// malicious or hijacked source from streaming an unbounded body that exhausts
// process memory. 64 MiB is deliberately generous: a pathological or
// future-format subscription still succeeds, and the LimitReader bound means
// the reader never holds the whole body in RAM past the cap. Every other
// external-body read in the codebase is similarly bounded (backupBodyLimit in
// internal/api/backup.go, decodeJSON's MaxBytesReader, download_bytes in
// checker).
const maxSourceBodyBytes = 64 << 20 // 64 MiB

// HTTPFetcher is the production Fetcher backed by net/http.
type HTTPFetcher struct {
	Client    *http.Client
	UserAgent string
}

// safeHTTPFetcher is the package-level default client used when HTTPFetcher.Client
// is nil. It mirrors SubscriptionFetcher's redirect policy: every redirect target
// is re-validated against entry.IsBlockedURL so a 3xx to a private/loopback/
// link-local/unspecified address is refused (SSRF redirect defence-in-depth), and
// the redirect chain is capped at 10 hops. Legitimate redirects (http→https, or
// to a public CDN) are still followed — only private/reserved targets are blocked.
var safeHTTPFetcher = &http.Client{
	Transport: (&netguard.Policy{}).Transport(),
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if err := entry.IsBlockedURL(req.URL.String()); err != nil {
			return err
		}
		if len(via) >= 10 {
			return errTooManyRedirects
		}
		return nil
	},
}

// NewHTTPFetcher returns an HTTPFetcher whose *http.Client applies the same
// SSRF redirect guard as SubscriptionFetcher: each redirect target is validated
// against entry.IsBlockedURL, so a fetched source URL that responds 3xx to a
// private/loopback/internal address is not followed. Legitimate redirects
// (http→https, public CDN) remain allowed. Callers that need a custom client can
// still set HTTPFetcher.Client directly after construction, but then they own
// redirect safety.
func NewHTTPFetcher(userAgent string, policies ...*netguard.Policy) *HTTPFetcher {
	client := safeHTTPFetcher
	if len(policies) > 0 && policies[0] != nil {
		client = &http.Client{Transport: policies[0].Transport(), CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errTooManyRedirects
			}
			return nil
		}}
	}
	return &HTTPFetcher{Client: client, UserAgent: userAgent}
}

func NewHTTPFetcherWithTransport(userAgent string, transport http.RoundTripper) *HTTPFetcher {
	return &HTTPFetcher{UserAgent: userAgent, Client: &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errTooManyRedirects
			}
			return nil
		},
	}}
}

// Fetch sends a GET request with the configured User-Agent and returns the
// body. The body is capped at maxSourceBodyBytes: a larger body is rejected
// with an error so a malicious or hijacked source cannot exhaust process
// memory by streaming an arbitrarily large response. When f.Client is nil a
// package-level safe default client is used whose CheckRedirect re-runs
// entry.IsBlockedURL on every redirect, blocking 302-to-intranet SSRF bypasses.
func (f *HTTPFetcher) Fetch(ctx context.Context, url string) ([]byte, error) {
	client := f.Client
	if client == nil {
		client = safeHTTPFetcher
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if f.UserAgent != "" {
		req.Header.Set("User-Agent", f.UserAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("fetch %s: status %d", url, resp.StatusCode)
	}
	// Bound the read at maxSourceBodyBytes+1 so an over-limit body is
	// detectable by length: io.ReadAll on a LimitReader returns whatever was
	// read up to the limit without an error when the limit is hit, so we
	// reject explicitly when the returned length exceeds the cap.
	limit := int64(maxSourceBodyBytes)
	if requested, ok := ctx.Value(sourceBodyLimitKey{}).(int64); ok {
		limit = min(limit, requested)
	}
	limited := io.LimitReader(resp.Body, limit+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("fetch %s: body exceeds %d bytes", url, limit)
	}
	return data, nil
}

// Source is the pluggable fetch source interface.
type Source interface {
	Name() string
	Fetch(ctx context.Context) ([]model.RawProxy, error)
}

// Manager builds and holds the registered sources from a config. It is safe
// for concurrent use: Sources()/FetchSource()/SourceName() read under an
// RLock, and Rebuild swaps the slice + map atomically under a write lock so a
// source added/edited/removed via the API is visible to the next FetchAll
// without a process restart.
type Manager struct {
	mu          sync.RWMutex
	sources     []Source
	registered  []RegisteredSource
	byID        map[string]Source
	roundBudget time.Duration
}

type RegisteredSource struct {
	ID string
	Source
}

// NewManager constructs enabled sources from cfg using fetch as the HTTP
// backend. Disabled sources are skipped. It is equivalent to constructing an
// empty Manager and calling Rebuild once, but returns an error up front so a
// bad config fails fast at startup instead of producing an empty pool.
func NewManager(cfg *config.Config, fetch Fetcher) (*Manager, error) {
	m := &Manager{byID: map[string]Source{}}
	if err := m.rebuildLocked(cfg, fetch); err != nil {
		return nil, err
	}
	return m, nil
}

// Rebuild reconstructs the enabled source set from cfg using fetch as the HTTP
// backend. It builds into a temporary slice/map first; only on full success
// does it atomically swap the live set under the write lock, so a single bad
// source entry (unknown type, etc.) cannot wipe the currently-serving set —
// the existing sources keep serving until the operator fixes the entry and
// retries. This is the live-reload path: the Sources admin page calls it after
// persisting a create/update/delete so the scheduler's next FetchAll sees the
// new source set without a restart.
func (m *Manager) Rebuild(cfg *config.Config, fetch Fetcher) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rebuildLocked(cfg, fetch)
}

// rebuildLocked is the shared build loop used by both NewManager (initial
// construction, no prior set to preserve) and Rebuild (hot swap). Callers must
// hold m.mu (write). On error the live sources/byID are left untouched.
func (m *Manager) rebuildLocked(cfg *config.Config, fetch Fetcher) error {
	sources := make([]Source, 0, len(cfg.Sources))
	registered := make([]RegisteredSource, 0, len(cfg.Sources))
	byID := make(map[string]Source, len(cfg.Sources))
	var budget time.Duration
	for _, sc := range cfg.Sources {
		if !sc.Enabled {
			continue
		}
		s, err := build(sc, fetch, cfg.UserAgent)
		if err != nil {
			return fmt.Errorf("source %q: %w", sc.Name, err)
		}
		sources = append(sources, s)
		id := store.SourceID(sc.Name, sc.URL)
		if _, exists := byID[id]; exists {
			return fmt.Errorf("duplicate source identity %q", id)
		}
		byID[id] = s
		registered = append(registered, RegisteredSource{ID: id, Source: s})
		budget += sourceTimeout(sc.TimeoutS)
	}
	if budget > 0 {
		budget += roundBudgetOverhead
	}
	m.sources = sources
	m.registered = registered
	m.byID = byID
	m.roundBudget = budget
	return nil
}

// build constructs a single source from its config entry. The Fetcher is wrapped
// with the source's configured timeout so a stalled source cannot hang the round.
func build(sc config.SourceConfig, fetch Fetcher, userAgent string) (Source, error) {
	if err := model.ValidateExtraction(sc.ExtractRegex); err != nil {
		return nil, err
	}
	if sc.ExtractRegex != "" && fetch != nil {
		fetch = extractionFetcher{inner: fetch, pattern: regexp.MustCompile(sc.ExtractRegex)}
	}
	if fetch != nil {
		fetch = timeoutFetcher{inner: fetch, timeout: sourceTimeout(sc.TimeoutS)}
	}
	defaultScheme := sc.Scheme
	if defaultScheme == "" {
		defaultScheme = model.SchemeHTTP
	}
	switch sc.Type {
	case "subscription":
		return &Subscription{Name_: sc.Name, URL: sc.URL, Scheme: defaultScheme, Fetcher: fetch}, nil
	case "listparser":
		return &ListParser{Name_: sc.Name, URL: sc.URL, Scheme: defaultScheme, Fetcher: fetch}, nil
	case "clashyaml":
		return &ClashYAML{Name_: sc.Name, URL: sc.URL, Fetcher: fetch}, nil
	case "v2base64":
		return &V2Base64{Name_: sc.Name, URL: sc.URL, Scheme: defaultScheme, Fetcher: fetch}, nil
	case "geonode":
		return &GeoNode{Name_: sc.Name, URL: sc.URL, Fetcher: fetch}, nil
	default:
		return nil, fmt.Errorf("unknown source type %q", sc.Type)
	}
}

// Sources returns a copy of the registered enabled sources. The copy is taken
// under the read lock so a concurrent Rebuild cannot race with the caller's
// iteration — callers (multiFetcher.FetchAll, the scheduler) receive a stable
// snapshot even as another goroutine rebuilds the set from an API edit.
func (m *Manager) Sources() []Source {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Source, len(m.sources))
	copy(out, m.sources)
	return out
}

func (m *Manager) RegisteredSources() []RegisteredSource {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]RegisteredSource(nil), m.registered...)
}

// FetchSource fetches a single source by its stable id (store.SourceID). It
// returns an error matching store.ErrSourceNotFound semantics when no enabled
// source matches, so the scheduler's RefreshSource can attribute failures.
// The byID lookup is under the read lock so it sees the most recent Rebuild.
func (m *Manager) FetchSource(ctx context.Context, id string) ([]model.RawProxy, error) {
	m.mu.RLock()
	s, ok := m.byID[id]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("source %s: %w", id, store.ErrSourceNotFound)
	}
	raws, err := s.Fetch(ctx)
	for i := range raws {
		raws[i].SourceID = id
		raws[i].Source = s.Name()
	}
	return raws, err
}

// SourceName returns the name of the source with the given id, or "" when not
// found. Used by the scheduler to attribute fetched nodes to their source.
// The byID lookup is under the read lock so it sees the most recent Rebuild.
func (m *Manager) SourceName(id string) string {
	m.mu.RLock()
	s, ok := m.byID[id]
	m.mu.RUnlock()
	if !ok {
		return ""
	}
	return s.Name()
}

// GetRoundBudget returns the aggregate deadline for one FetchAll round: the sum
// of every enabled source's timeout (defaultSourceTimeout when unset) plus a
// small overhead, so a round in which every source times out still terminates.
// Zero when no source is enabled. The manager fetches sources sequentially, so
// this is the outer bound complementing each source's own timeout.
func (m *Manager) GetRoundBudget() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.roundBudget
}

// ConfigFromStoreSources maps persisted source records to the config form the
// Manager builds adapters from. It carries Scheme and TimeoutS through (the
// store persists them per source), so a socks-only list source is not silently
// re-labeled http and its fetch timeout is honored. Non-fetchable records
// (manual/empty-URL pseudo-sources) are dropped — see isFetchableSource. The
// store is the single source of truth for the
// live source set (Sources CRUD writes it; the Manager reads it), while
// config.SourceConfig is only the startup seed — so this converter is what keeps
// CRUD, periodic fetch and manual refresh reading the same set.
//
// The two vocabularies differ: store.Source.Type is
// subscription|manual|list|geonode|clash|base64 and its Format is
// auto|base64|clash|json|raw|csv, while the Manager's adapter types are
// listparser|clashyaml|v2base64|geonode|subscription. An explicit format takes
// precedence over the stored adapter; auto uses content detection.
func ConfigFromStoreSources(srcs []store.Source) []config.SourceConfig {
	out := make([]config.SourceConfig, 0, len(srcs))
	for _, s := range srcs {
		if !isFetchableSource(s) {
			continue
		}
		out = append(out, config.SourceConfig{
			ExtractRegex:    s.ExtractRegex,
			Name:            s.Name,
			Type:            adapterType(s.Type, s.Format),
			URL:             s.URL,
			Enabled:         s.Enabled,
			Scheme:          s.Scheme,
			TimeoutS:        s.TimeoutS,
			RefreshInterval: s.RefreshInterval,
		})
	}
	return out
}

// isFetchableSource reports whether a persisted source can be fetched at all.
// A "manual" source is a pseudo-record the importer persists to represent
// "nodes imported by hand": it has an empty URL and exists only so the origin
// shows in the sources listing. Feeding it to the Manager would make it a live
// source that fails every round on an empty URL and inflates GetRoundBudget by
// a full per-source timeout. Any other record with a blank URL is equally
// unfetchable, so it is dropped too.
func isFetchableSource(s store.Source) bool {
	return s.Type != "manual" && strings.TrimSpace(s.URL) != ""
}

// adapterType resolves a persisted source's (type, format) pair to a Manager
// adapter type.
func adapterType(storeType, format string) string {
	switch format {
	case "auto":
		return "subscription"
	case "clash":
		return "clashyaml"
	case "base64":
		return "v2base64"
	case "json":
		return "geonode"
	case "raw":
		return "listparser"
	}
	switch storeType {
	case "listparser", "clashyaml", "v2base64", "geonode":
		return storeType
	case "clash":
		return "clashyaml"
	case "base64":
		return "v2base64"
	case "list":
		return "listparser"
	case "manual":
		return "listparser"
	}
	return "subscription"
}
