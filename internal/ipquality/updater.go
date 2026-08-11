package ipquality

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

// Updater downloads the IP-quality databases (ASN MMDB + VPN/Tor CIDR lists) on
// a schedule and atomically hot-swaps them into an Evaluator. It mirrors
// internal/geo's MMDBUpdater pattern: downloads are atomic (.tmp → rename),
// content-identical re-downloads are skipped, and a failed download leaves the
// previously-loaded set in place (no restart needed).
//
// All three source kinds share one download primitive but validate + parse
// differently: the ASN file is opened with geoip2 (any valid MMDB), the VPN and
// Tor lists are parsed as text into prefixSets, and the IP2Proxy BIN is opened
// with the in-package ip2location.Reader.
type Updater struct {
	dir       string
	asnURLs   []string
	vpnURLs   []string
	torURLs   []string
	ip2URLs   []string
	interval  time.Duration
	client    *http.Client
	target    *Evaluator
	userAgent string

	stop chan struct{}
	done chan struct{}
	logf func(format string, args ...any)
}

// UpdaterOption configures an Updater.
type UpdaterOption func(*Updater)

// WithUpdaterHTTPClient overrides the download client.
func WithUpdaterHTTPClient(c *http.Client) UpdaterOption {
	return func(u *Updater) { u.client = c }
}

// WithUpdaterUserAgent sets the User-Agent header on downloads.
func WithUpdaterUserAgent(ua string) UpdaterOption {
	return func(u *Updater) { u.userAgent = ua }
}

// WithUpdaterLogger wires a logger; default is a no-op.
func WithUpdaterLogger(fn func(format string, args ...any)) UpdaterOption {
	return func(u *Updater) {
		if fn != nil {
			u.logf = fn
		}
	}
}

// NewUpdater builds an Updater that fetches the ASN / VPN / Tor / IP2Proxy
// sources into dir and pushes the results into target on interval. An initial
// download runs immediately when Start is called.
func NewUpdater(dir string, asn, vpn, tor, ip2 []string, interval time.Duration, target *Evaluator, opts ...UpdaterOption) *Updater {
	u := &Updater{
		dir:      dir,
		asnURLs:  asn,
		vpnURLs:  vpn,
		torURLs:  tor,
		ip2URLs:  ip2,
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
func (u *Updater) Start(ctx context.Context) {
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

// Stop signals the loop to exit and waits for it. Idempotent.
func (u *Updater) Stop() {
	select {
	case <-u.stop:
	default:
		close(u.stop)
	}
	<-u.done
}

// InitialBuild loads any already-downloaded DBs/lists from disk without fetching,
// so the evaluator is populated before the first network download completes.
func (u *Updater) InitialBuild() {
	if r, ok := u.loadASNFromDisk(); ok {
		u.target.SetASN(r)
	}
	if s, ok := u.loadListFromDisk("vpn"); ok {
		u.target.SetVPN(s)
	}
	if s, ok := u.loadListFromDisk("tor"); ok {
		u.target.SetTor(s)
	}
	if r, ok := u.loadIP2FromDisk(); ok {
		u.target.SetIP2(r)
	}
}

// refresh downloads every source (skipping unchanged) and atomically swaps each
// result into the evaluator. Each source kind is independent: a VPN list failure
// does not block the ASN refresh.
func (u *Updater) refresh(ctx context.Context) {
	if err := os.MkdirAll(u.dir, 0o755); err != nil {
		u.logf("ipquality: mkdir %s: %v", u.dir, err)
		return
	}
	var wg sync.WaitGroup
	// ASN: last URL wins (later sources override earlier); pick the first that
	// opens as a valid MMDB.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if r, ok := u.refreshASN(ctx); ok {
			u.target.SetASN(r)
			u.logf("ipquality: asn mmdb loaded")
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if s, ok := u.refreshList(ctx, "vpn", u.vpnURLs); ok {
			u.target.SetVPN(s)
			u.logf("ipquality: vpn list loaded (%d prefixes)", s.len())
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if s, ok := u.refreshList(ctx, "tor", u.torURLs); ok {
			u.target.SetTor(s)
			u.logf("ipquality: tor list loaded (%d prefixes)", s.len())
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if r, ok := u.refreshIP2(ctx); ok {
			u.target.SetIP2(r)
			u.logf("ipquality: ip2proxy bin loaded (type=%d col=%d ipv4=%d)",
				r.Header().DatabaseType, r.Header().DatabaseCol, r.Header().IPv4Count)
		}
	}()
	wg.Wait()
}

// refreshASN downloads the first ASN URL that yields a valid MMDB and returns an
// open geoip2 reader. The reader is owned by the evaluator (closed on swap).
func (u *Updater) refreshASN(ctx context.Context) (*geoip2.Reader, bool) {
	for _, url := range u.asnURLs {
		path, ok := u.download(ctx, url, "asn.mmdb")
		if !ok {
			continue
		}
		r, err := geoip2.Open(path)
		if err != nil {
			u.logf("ipquality: open asn %s: %v", path, err)
			continue
		}
		return r, true
	}
	return nil, false
}

// refreshList downloads the first list URL that yields a non-empty prefixSet.
func (u *Updater) refreshList(ctx context.Context, kind string, urls []string) (*prefixSet, bool) {
	for _, url := range urls {
		path, ok := u.download(ctx, url, kind+".txt")
		if !ok {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		s := parsePrefixSet(f)
		_ = f.Close()
		if s.len() == 0 {
			continue
		}
		return s, true
	}
	return nil, false
}

// loadASNFromDisk opens the first on-disk asn.mmdb that geoip2 can read.
func (u *Updater) loadASNFromDisk() (*geoip2.Reader, bool) {
	entries, err := os.ReadDir(u.dir)
	if err != nil {
		return nil, false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".mmdb") {
			continue
		}
		r, err := geoip2.Open(filepath.Join(u.dir, e.Name()))
		if err == nil {
			return r, true
		}
	}
	return nil, false
}

// loadListFromDisk parses the first on-disk <kind>.txt into a prefixSet.
func (u *Updater) loadListFromDisk(kind string) (*prefixSet, bool) {
	path := filepath.Join(u.dir, kind+".txt")
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	s := parsePrefixSet(f)
	if s.len() == 0 {
		return nil, false
	}
	return s, true
}

// refreshIP2 downloads the first IP2Proxy BIN URL that opens as a valid BIN and
// returns an open Reader. The reader is owned by the evaluator (closed on swap).
// Only a BIN that parses successfully (valid header + non-zero column count) is
// swapped in, so a corrupt download never replaces a working database.
//
// The downloaded file is validated with Open BEFORE the atomic rename replaces
// the on-disk copy: a corrupt download is written to ip2proxy.bin.tmp, fails to
// open, and is removed, leaving the previously-downloaded good BIN in place.
func (u *Updater) refreshIP2(ctx context.Context) (*Reader, bool) {
	for _, url := range u.ip2URLs {
		path, ok := u.downloadIP2(ctx, url, "ip2proxy.bin")
		if !ok {
			continue
		}
		r, err := Open(path)
		if err != nil {
			u.logf("ipquality: open ip2proxy %s: %v", path, err)
			continue
		}
		return r, true
	}
	return nil, false
}

// downloadIP2 is like download but validates the downloaded file with Open
// before the atomic rename, so a corrupt download never replaces a working BIN
// on disk. The temp file is left in place for the caller's Open; on validation
// failure it is removed.
func (u *Updater) downloadIP2(ctx context.Context, url, name string) (string, bool) {
	final := filepath.Join(u.dir, name)
	tmp := final + ".tmp"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", false
	}
	if u.userAgent != "" {
		req.Header.Set("User-Agent", u.userAgent)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		u.logf("ipquality: get %s: %v", url, err)
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		u.logf("ipquality: %s: status %d", url, resp.StatusCode)
		return "", false
	}
	f, err := os.Create(tmp)
	if err != nil {
		return "", false
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", false
	}
	_ = f.Close()
	sum := hex.EncodeToString(h.Sum(nil))
	// Content-identical to the existing file? Skip the swap.
	if prev, err := os.ReadFile(final); err == nil {
		psum := sha256.Sum256(prev)
		if hex.EncodeToString(psum[:]) == sum {
			_ = os.Remove(tmp)
			return final, true
		}
	}
	// Validate the downloaded file BEFORE replacing the good copy on disk. A
	// corrupt/partial download fails to open and is removed, leaving the
	// previously-downloaded good BIN in place.
	if _, err := Open(tmp); err != nil {
		_ = os.Remove(tmp)
		u.logf("ipquality: %s: invalid ip2proxy bin (%v)", url, err)
		return "", false
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", false
	}
	return final, true
}

// loadIP2FromDisk opens the first on-disk IP2Proxy BIN (.bin) that the reader
// can parse.
func (u *Updater) loadIP2FromDisk() (*Reader, bool) {
	// Prefer the canonical name first.
	if r, err := Open(filepath.Join(u.dir, "ip2proxy.bin")); err == nil {
		return r, true
	}
	// Fall back to any .bin file in the dir.
	entries, err := os.ReadDir(u.dir)
	if err != nil {
		return nil, false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".bin") {
			continue
		}
		r, err := Open(filepath.Join(u.dir, e.Name()))
		if err == nil {
			return r, true
		}
	}
	return nil, false
}

// download fetches url into dir/name, skipping the write when the body's sha256
// matches the existing file (identical content = no-op). Returns the final path
// and ok=false on any failure.
func (u *Updater) download(ctx context.Context, url, name string) (string, bool) {
	final := filepath.Join(u.dir, name)
	tmp := final + ".tmp"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", false
	}
	if u.userAgent != "" {
		req.Header.Set("User-Agent", u.userAgent)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		u.logf("ipquality: get %s: %v", url, err)
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		u.logf("ipquality: %s: status %d", url, resp.StatusCode)
		return "", false
	}
	f, err := os.Create(tmp)
	if err != nil {
		return "", false
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", false
	}
	_ = f.Close()
	sum := hex.EncodeToString(h.Sum(nil))
	if prev, err := os.ReadFile(final); err == nil {
		psum := sha256.Sum256(prev)
		if hex.EncodeToString(psum[:]) == sum {
			_ = os.Remove(tmp)
			return final, true
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", false
	}
	return final, true
}

// FormatInterval is a small helper for log output.
func (u *Updater) FormatInterval() string { return fmt.Sprint(u.interval) }
