package geo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- httpResolver TTL expiry re-query (test #24) ---------------------------

// TestHTTPResolverTTLExpiry verifies a cached success is re-fetched after the TTL
// expires.
func TestHTTPResolverTTLExpiry(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()

	// 50ms TTL so the test is fast.
	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()), WithResolverCacheTTL(50*time.Millisecond))

	code, _, err := res.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
	assert.Equal(t, int32(1), atomic.LoadInt32(&calls))

	// Within TTL: no new call.
	_, _, _ = res.Country(context.Background(), "1.2.3.4")
	assert.Equal(t, int32(1), atomic.LoadInt32(&calls))

	// Wait for TTL to expire.
	time.Sleep(60 * time.Millisecond)

	// After TTL: re-fetches.
	code, _, err = res.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
	assert.Equal(t, int32(2), atomic.LoadInt32(&calls))
}

// --- httpResolver inflight single-flight (test #25) -----------------------

// TestHTTPResolverInflightSingleFlight verifies 50 concurrent lookups for the
// same IP result in only 1 HTTP request (the leader fetches; followers wait and
// read the cache).
func TestHTTPResolverInflightSingleFlight(t *testing.T) {
	var calls int32
	// Gate the server so all 50 goroutines queue before the first response.
	srvStarted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		// Brief delay so followers stack up behind the lock.
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()
	close(srvStarted)

	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()), WithResolverCacheTTL(time.Minute))

	var wg sync.WaitGroup
	const n = 50
	results := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			code, _, _ := res.Country(context.Background(), "1.2.3.4")
			results[idx] = code
		}(i)
	}
	wg.Wait()

	assert.Equal(t, int32(1), atomic.LoadInt32(&calls), "50 concurrent lookups must fan into 1 HTTP call")
	for _, code := range results {
		assert.Equal(t, "US", code)
	}
}

// TestHTTPResolverInflightCleanup verifies the inflight map does not grow
// unboundedly: after looking up multiple IPs, the map should not retain one
// entry per ever-queried IP (the M5 fix: entries are cleaned up when no
// goroutine is waiting on them).
func TestHTTPResolverInflightCleanup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()

	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()), WithResolverCacheTTL(time.Minute))
	hr := res.(*httpResolver)

	// Look up 20 different IPs sequentially.
	for i := 0; i < 20; i++ {
		ip := "10.0." + itoa(i/256) + "." + itoa(i%256)
		_, _, _ = res.Country(context.Background(), ip)
	}

	// After all lookups complete, the inflight map should be empty (no waiters).
	hr.ifMu.Lock()
	inflightCount := len(hr.inflight)
	hr.ifMu.Unlock()
	assert.Equal(t, 0, inflightCount, "inflight map must be cleaned up after lookups complete")
}

// --- multiResolver.Replace concurrent Country safety (test #26) ------------

// TestMultiResolverReplaceConcurrent verifies Replace is safe to call while
// Country lookups are in flight.
func TestMultiResolverReplaceConcurrent(t *testing.T) {
	m := NewMultiResolver(&stubResolver{code: "US", name: "United States"})

	// Hammer Country while Replace swaps the resolver set.
	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Reader goroutines.
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, _, _ = m.Country(context.Background(), "1.2.3.4")
				}
			}
		}()
	}

	// Swapper goroutine.
	go func() {
		for i := 0; i < 100; i++ {
			m.Replace([]Resolver{&stubResolver{code: "DE", name: "Germany"}})
			m.Replace([]Resolver{&stubResolver{code: "US", name: "United States"}})
		}
		close(stop)
	}()

	wg.Wait()
	// If we got here without panicking or racing, the test passes.
}

// --- MMDBUpdater download failure (test #20) -------------------------------

// TestMMDBUpdaterDownloadHTTPError verifies a >=400 status returns ok=false.
func TestMMDBUpdaterDownloadHTTPError(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	u := NewMMDBUpdater(dir, []string{srv.URL}, 24*time.Hour, NewMultiResolver())
	_, ok := u.download(context.Background(), srv.URL)
	assert.False(t, ok)
}

// TestMMDBUpdaterDownloadCorruptNoReplace verifies a corrupt download (invalid
// MMDB) does not replace a working file on disk.
func TestMMDBUpdaterDownloadCorruptNoReplace(t *testing.T) {
	dir := t.TempDir()
	// Stage a "working" MMDB (we can't make a real one, but we stage bytes and
	// check they survive — the geoip2.Open validation will fail on the corrupt
	// download, preventing the rename).
	workingBytes := []byte("working-mmdb-bytes")
	finalPath := filepath.Join(dir, sourceFilename("http://working.example/db.mmdb"))
	require.NoError(t, os.WriteFile(finalPath, workingBytes, 0o644))

	// Serve corrupt bytes.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("corrupt-not-an-mmdb"))
	}))
	defer srv.Close()

	u := NewMMDBUpdater(dir, []string{srv.URL}, 24*time.Hour, NewMultiResolver())
	_, ok := u.download(context.Background(), srv.URL)
	assert.False(t, ok, "corrupt download must not succeed")

	// The original working file must be untouched.
	got, err := os.ReadFile(finalPath)
	require.NoError(t, err)
	assert.Equal(t, workingBytes, got)

	// No .tmp file should remain.
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasSuffix(e.Name(), ".tmp"), "no .tmp file should remain: %s", e.Name())
	}
}

// --- MMDBUpdater concurrent download + sha256 dedup (test #22) -------------

// TestMMDBUpdaterConcurrentDownload verifies the refresh path handles multiple
// sources concurrently without panicking. Since we can't create real MMDB
// files, the sources serve junk; the downloader validates and rejects each,
// leaving no resolver swapped in. The dedup-by-sha256 path is exercised by
// TestMMDBUpdaterLoadAllFromDiskDedups (identical bytes under different names).
func TestMMDBUpdaterConcurrentDownload(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("identical-junk")
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv1.Close()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv2.Close()

	target := NewMultiResolver()
	u := NewMMDBUpdater(dir, []string{srv1.URL, srv2.URL}, 24*time.Hour, target)
	u.refresh(context.Background())

	// Both downloads fail validation (junk isn't a valid MMDB), so no
	// resolvers are swapped in and no .tmp files are left behind.
	assert.Equal(t, 0, target.SourceCount())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasSuffix(e.Name(), ".tmp"), "no .tmp file should remain: %s", e.Name())
	}
}

// --- MMDBUpdater Start/Stop lifecycle + InitialBuild (test #23) ------------

// TestMMDBUpdaterStartStop verifies the Start/Stop lifecycle runs one refresh
// then exits cleanly on Stop.
func TestMMDBUpdaterStartStop(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-an-mmdb"))
	}))
	defer srv.Close()

	target := NewMultiResolver()
	u := NewMMDBUpdater(dir, []string{srv.URL}, 100*time.Millisecond, target)

	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		u.Start(ctx)
		close(done)
	}()

	// Give it time to run one refresh.
	time.Sleep(50 * time.Millisecond)

	u.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("MMDBUpdater did not stop")
	}
}

// TestMMDBUpdaterInitialBuild verifies disk-staged files are loaded without a
// network fetch. Without real MMDBs we verify only that junk files don't open
// and the method doesn't panic.
func TestMMDBUpdaterInitialBuild(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "GeoLite2.mmdb"), []byte("junk"), 0o644))

	target := NewMultiResolver()
	u := NewMMDBUpdater(dir, []string{"http://unused.example"}, 24*time.Hour, target)
	u.InitialBuild()
	// No valid MMDB → no resolvers loaded.
	assert.Equal(t, 0, target.SourceCount())
}

// --- MMDBUpdater loadAllFromDisk stray tmp cleanup -------------------------

// TestMMDBUpdaterLoadAllFromDiskCleansTmp verifies stray .mmdb.tmp files are
// removed on load.
func TestMMDBUpdaterLoadAllFromDiskCleansTmp(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "stale.mmdb.tmp"), []byte("partial"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "real.mmdb"), []byte("junk"), 0o644))

	u := NewMMDBUpdater(dir, nil, 24*time.Hour, NewMultiResolver())
	_ = u.loadAllFromDisk()

	_, err := os.Stat(filepath.Join(dir, "stale.mmdb.tmp"))
	assert.True(t, os.IsNotExist(err), "stray .mmdb.tmp must be removed")
}

// --- MMDBUpdater empty sources ---------------------------------------------

// TestMMDBUpdaterEmptySources verifies refresh with no sources is a no-op.
func TestMMDBUpdaterEmptySources(t *testing.T) {
	dir := t.TempDir()
	target := NewMultiResolver()
	u := NewMMDBUpdater(dir, nil, 24*time.Hour, target)
	u.refresh(context.Background())
	assert.Equal(t, 0, target.SourceCount())
}

// --- httpResolver concurrent different IPs -----------------------------------

// TestHTTPResolverConcurrentDifferentIPs verifies concurrent lookups for
// different IPs each get their own HTTP call (no false single-flight).
func TestHTTPResolverConcurrentDifferentIPs(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()

	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()), WithResolverCacheTTL(time.Minute))

	var wg sync.WaitGroup
	const n = 10
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ip := "10.0.0." + itoa(idx+1)
			_, _, _ = res.Country(context.Background(), ip)
		}(i)
	}
	wg.Wait()
	assert.Equal(t, int32(n), atomic.LoadInt32(&calls), "each different IP must get its own HTTP call")
}

// --- httpResolver inflight map stays small under load ----------------------

// TestHTTPResolverInflightMapBounded verifies that under a mix of concurrent
// and sequential lookups, the inflight map does not grow unboundedly.
func TestHTTPResolverInflightMapBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()

	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()), WithResolverCacheTTL(time.Minute))
	hr := res.(*httpResolver)

	// 100 sequential + 50 concurrent lookups across different IPs.
	for i := 0; i < 100; i++ {
		ip := "172.16." + itoa(i/256) + "." + itoa(i%256)
		_, _, _ = res.Country(context.Background(), ip)
	}

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ip := "192.168.1." + itoa(idx+1)
			_, _, _ = res.Country(context.Background(), ip)
		}(i)
	}
	wg.Wait()

	// After all lookups complete, inflight should be empty.
	hr.ifMu.Lock()
	count := len(hr.inflight)
	hr.ifMu.Unlock()
	assert.Equal(t, 0, count, "inflight map must be empty after all lookups complete")
}

// --- helpers ----------------------------------------------------------------

// itoa is a small int→string helper for test IP construction.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
