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
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// Fetcher abstracts the HTTP client used by sources. The default implementation
// is *http.Client; tests pass a stub returning pre-baked bodies.
type Fetcher interface {
	Fetch(ctx context.Context, url string) ([]byte, error)
}

// HTTPFetcher is the production Fetcher backed by net/http.
type HTTPFetcher struct {
	Client    *http.Client
	UserAgent string
}

// Fetch sends a GET request with the configured User-Agent and returns the body.
func (f *HTTPFetcher) Fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if f.UserAgent != "" {
		req.Header.Set("User-Agent", f.UserAgent)
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("fetch %s: status %d", url, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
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
	mu      sync.RWMutex
	sources []Source
	byID    map[string]Source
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
	byID := make(map[string]Source, len(cfg.Sources))
	for _, sc := range cfg.Sources {
		if !sc.Enabled {
			continue
		}
		s, err := build(sc, fetch, cfg.UserAgent)
		if err != nil {
			return fmt.Errorf("source %q: %w", sc.Name, err)
		}
		sources = append(sources, s)
		byID[store.SourceID(sc.Name, sc.URL)] = s
	}
	m.sources = sources
	m.byID = byID
	return nil
}

// build constructs a single source from its config entry.
func build(sc config.SourceConfig, fetch Fetcher, userAgent string) (Source, error) {
	defaultScheme := sc.Scheme
	if defaultScheme == "" {
		defaultScheme = model.SchemeHTTP
	}
	switch sc.Type {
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
	return s.Fetch(ctx)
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
