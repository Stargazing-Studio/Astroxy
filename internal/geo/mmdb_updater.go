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

// MMDBUpdater downloads a set of MMDB files into a local directory on a
// schedule and hot-swaps them into a multiResolver. It lets the pool run with
// up-to-date offline GeoIP with no external API rate limits and no restart.
//
// Downloads are atomic: each file is written to <name>.tmp and renamed only
// after geoip2.Open succeeds, so a corrupt or partial download never replaces a
// working database. A download that fails or yields an unopenable file is
// skipped; previously downloaded copies are reused on the next refresh.
type MMDBUpdater struct {
	dir       string
	sources   []string
	interval  time.Duration
	client    *http.Client
	target    *multiResolver
	userAgent string

	stop chan struct{}
	done chan struct{}

	logf func(format string, args ...any)
}

// MMDBUpdaterOption configures an MMDBUpdater.
type MMDBUpdaterOption func(*MMDBUpdater)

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
	u := &MMDBUpdater{
		dir:      dir,
		sources:  sources,
		interval: interval,
		client:   &http.Client{Timeout: 90 * time.Second},
		target:   target,
		stop:     make(chan struct{}),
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
	defer close(u.done)
	u.refresh(ctx)
	t := time.NewTicker(u.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.stop:
			return
		case <-t.C:
			u.refresh(ctx)
		}
	}
}

// Stop signals the updater's loop to exit and waits for it. It is idempotent.
func (u *MMDBUpdater) Stop() {
	select {
	case <-u.stop:
	default:
		close(u.stop)
	}
	<-u.done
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
	var (
		mu      sync.Mutex
		results []Resolver
		seen    = make(map[string]bool)
	)
	var wg sync.WaitGroup
	for _, src := range u.sources {
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			path, ok := u.download(ctx, url)
			if !ok {
				return
			}
			sum, err := fileSha256(path)
			if err != nil {
				return
			}
			r, err := NewMMDBResolver(path)
			if err != nil {
				u.logf("geo mmdb: open %s: %v", path, err)
				return
			}
			mu.Lock()
			if !seen[sum] {
				seen[sum] = true
				results = append(results, r)
			} else {
				if c, ok := r.(interface{ Close() error }); ok {
					_ = c.Close()
				}
			}
			mu.Unlock()
		}(src)
	}
	wg.Wait()
	if len(results) == 0 {
		u.logf("geo mmdb: refresh produced no usable databases")
		return
	}
	u.target.Replace(results)
	u.logf("geo mmdb: federated %d/%d databases", len(results), len(u.sources))
}

// loadAllFromDisk opens every MMDB already present in dir, de-duplicating by
// content sha256 so a manually staged copy and the updater's hash-named copy of
// the same database (identical bytes, different filenames) are opened only
// once. Stray ".mmdb.tmp" files from a prior interrupted download are removed.
func (u *MMDBUpdater) loadAllFromDisk() []Resolver {
	entries, err := os.ReadDir(u.dir)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []Resolver
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		// Clean up leftover partial downloads from a crashed/interrupted run.
		if strings.HasSuffix(e.Name(), ".mmdb.tmp") {
			_ = os.Remove(filepath.Join(u.dir, e.Name()))
			continue
		}
		if filepath.Ext(e.Name()) != ".mmdb" {
			continue
		}
		p := filepath.Join(u.dir, e.Name())
		sum, err := fileSha256(p)
		if err != nil {
			continue
		}
		if seen[sum] {
			// Identical content already loaded under another name; skip.
			continue
		}
		seen[sum] = true
		r, err := NewMMDBResolver(p)
		if err != nil {
			continue
		}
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
	if resp.StatusCode >= 400 {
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
	_ = f.Close()

	// Content-identical to the existing file? Skip the swap.
	sum := hex.EncodeToString(h.Sum(nil))
	if prev, err := os.ReadFile(final); err == nil {
		psum := sha256.Sum256(prev)
		if hex.EncodeToString(psum[:]) == sum {
			_ = os.Remove(tmp)
			return final, true
		}
	}

	// Validate before swapping so a corrupt download never replaces a good DB.
	if _, err := geoip2.Open(tmp); err != nil {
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
