package geo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/geoip2-golang"
)

// fileSha256 returns the hex sha256 of the file at path, or an error.
func fileSha256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// MMDBSource is a single federated MMDB URL. Order matters: earlier sources
// have higher priority (their hits shadow later ones).
type MMDBSource struct {
	URL string
}

// MMDBUpdater refreshes sources in configuration order, retaining valid cached
// files when downloads fail. Only validated, closed files replace the cache.
type MMDBUpdater struct {
	dir       string
	sources   []string
	interval  time.Duration
	client    *http.Client
	target    *multiResolver
	userAgent string

	lifecycleMu sync.Mutex
	started     bool
	stopped     bool
	cancel      context.CancelFunc
	done        chan struct{}

	logf func(format string, args ...any)
}

// MMDBUpdaterOption configures an MMDBUpdater.
type MMDBUpdaterOption func(*MMDBUpdater)

func WithMMDBClient(client *http.Client) MMDBUpdaterOption {
	return func(u *MMDBUpdater) {
		if client != nil {
			u.client = client
		}
	}
}

// WithMMDBUserAgent sets the User-Agent header on downloads.
func WithMMDBUserAgent(ua string) MMDBUpdaterOption {
	return func(u *MMDBUpdater) { u.userAgent = ua }
}

// WithMMDBLogger wires a logger; default is a no-op.
func WithMMDBLogger(fn func(format string, args ...any)) MMDBUpdaterOption {
	return func(u *MMDBUpdater) {
		if fn != nil {
			u.logf = fn
		}
	}
}

// NewMMDBUpdater builds an updater that fetches sources into dir and pushes the
// resulting resolvers into target. interval is the refresh cadence; an initial
// download runs immediately when Start is called.
func NewMMDBUpdater(dir string, sources []string, interval time.Duration, target *multiResolver, opts ...MMDBUpdaterOption) *MMDBUpdater {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	unique := make([]string, 0, len(sources))
	seen := make(map[string]bool)
	for _, source := range sources {
		if !seen[source] {
			unique = append(unique, source)
			seen[source] = true
		}
	}
	u := &MMDBUpdater{
		dir:      dir,
		sources:  unique,
		interval: interval,
		client:   &http.Client{Timeout: 90 * time.Second},
		target:   target,
		done:     make(chan struct{}),
		logf:     func(string, ...any) {},
	}
	for _, o := range opts {
		o(u)
	}
	return u
}

// Start runs an immediate refresh then ticks on the interval until Stop. It
// blocks until stopped; callers should run it in its own goroutine.
func (u *MMDBUpdater) Start(ctx context.Context) {
	u.lifecycleMu.Lock()
	if u.started || u.stopped {
		u.lifecycleMu.Unlock()
		return
	}
	u.started = true
	ctx, u.cancel = context.WithCancel(ctx)
	u.lifecycleMu.Unlock()
	defer close(u.done)
	defer u.cancel()
	u.refresh(ctx)
	t := time.NewTicker(u.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			u.refresh(ctx)
		}
	}
}

// Stop also cancels a refresh currently waiting on the network.
func (u *MMDBUpdater) Stop() {
	u.lifecycleMu.Lock()
	u.stopped = true
	started := u.started
	if u.cancel != nil {
		u.cancel()
	}
	u.lifecycleMu.Unlock()
	if started {
		<-u.done
	}
}

// InitialBuild loads any already-downloaded MMDBs from disk without fetching,
// used at startup so the resolver is populated before the first network
// download completes (network may be slow or rate-limited).
func (u *MMDBUpdater) InitialBuild() {
	u.target.Replace(u.loadAllFromDisk())
}

// refresh downloads every source (skipping ones whose content is unchanged) and
// atomically swaps the federated resolver set.
func (u *MMDBUpdater) refresh(ctx context.Context) {
	if len(u.sources) == 0 {
		return
	}
	if err := os.MkdirAll(u.dir, 0o755); err != nil {
		u.logf("geo mmdb: mkdir %s: %v", u.dir, err)
		return
	}
	var wg sync.WaitGroup
	for _, src := range u.sources {
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			_, _ = u.download(ctx, url)
		}(src)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	// Failed downloads leave their last validated file available.
	results := u.loadAllFromDisk()
	if len(results) == 0 {
		u.logf("geo mmdb: refresh produced no usable databases")
		return
	}
	u.target.Replace(results)
	u.logf("geo mmdb: federated %d/%d databases", len(results), len(u.sources))
}

// Configured sources come first; manually staged databases remain fallbacks.
func (u *MMDBUpdater) loadAllFromDisk() []Resolver {
	paths := make([]string, 0, len(u.sources))
	configured := make(map[string]bool)
	for _, source := range u.sources {
		name := sourceFilename(source)
		configured[name] = true
		paths = append(paths, filepath.Join(u.dir, name))
	}
	entries, _ := os.ReadDir(u.dir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".mmdb.tmp") {
			_ = os.Remove(filepath.Join(u.dir, e.Name()))
			continue
		}
		if filepath.Ext(e.Name()) != ".mmdb" || configured[e.Name()] {
			continue
		}
		paths = append(paths, filepath.Join(u.dir, e.Name()))
	}
	seen := make(map[string]bool)
	var out []Resolver
	for _, path := range paths {
		sum, err := fileSha256(path)
		if err != nil || seen[sum] {
			continue
		}
		r, err := NewMMDBResolver(path)
		if err != nil {
			continue
		}
		seen[sum] = true
		out = append(out, r)
	}
	return out
}

// download fetches one source URL into dir, skipping the write when the body's
// sha256 matches the existing file (so identical content is a no-op). It
// validates the result by opening it with geoip2 before renaming into place.
// Returns the final path and ok=false on any failure.
func (u *MMDBUpdater) download(ctx context.Context, url string) (string, bool) {
	name := sourceFilename(url)
	final := filepath.Join(u.dir, name)
	tmp := final + ".tmp"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		u.logf("geo mmdb: req %s: %v", url, err)
		return "", false
	}
	if u.userAgent != "" {
		req.Header.Set("User-Agent", u.userAgent)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		u.logf("geo mmdb: get %s: %v", url, err)
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		u.logf("geo mmdb: %s: status %d", url, resp.StatusCode)
		return "", false
	}

	f, err := os.Create(tmp)
	if err != nil {
		u.logf("geo mmdb: create %s: %v", tmp, err)
		return "", false
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		u.logf("geo mmdb: write %s: %v", tmp, err)
		return "", false
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		u.logf("geo mmdb: close %s: %v", tmp, err)
		return "", false
	}
	if ctx.Err() != nil {
		_ = os.Remove(tmp)
		return "", false
	}

	// Content-identical to the existing file? Skip the swap.
	sum := hex.EncodeToString(h.Sum(nil))
	if previous, err := fileSha256(final); err == nil && previous == sum {
		_ = os.Remove(tmp)
		return final, true
	}

	reader, err := geoip2.Open(tmp)
	if reader != nil {
		closeErr := reader.Close()
		if err == nil {
			err = closeErr
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
		u.logf("geo mmdb: %s: invalid mmdb (%v)", url, err)
		return "", false
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		u.logf("geo mmdb: rename %s: %v", final, err)
		return "", false
	}
	return final, true
}

// mmdbHashPrefixLen is the number of hex chars (half the byte count) of the
// URL's sha256 used to derive the on-disk filename. 5 bytes -> 10 hex chars is
// short enough for filesystems while making cross-source collisions unlikely.
const mmdbHashPrefixLen = 5

// sourceFilename maps a source URL to a stable on-disk filename. The first 10
// hex chars of the URL's sha256 make collisions across sources unlikely while
// keeping filenames short and filesystem-safe.
func sourceFilename(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:mmdbHashPrefixLen]) + ".mmdb"
}

// FormatInterval is a small helper for log output.
func (u *MMDBUpdater) FormatInterval() string { return fmt.Sprint(u.interval) }
