package geo

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func countryFixture(t testing.TB, code string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/GeoIP2-Country-Test.mmdb")
	require.NoError(t, err)
	require.Contains(t, string(data), "\x42GB")
	return bytes.ReplaceAll(data, []byte("\x42GB"), append([]byte{0x42}, []byte(code)...))
}

func assertCountry(t *testing.T, r Resolver, want string) {
	t.Helper()
	code, _, err := r.Country(context.Background(), "81.2.69.160")
	require.NoError(t, err)
	require.Equal(t, want, code)
}

func TestMMDBDownloadUpdatesWhilePreviousReaderIsOpen(t *testing.T) {
	dir := t.TempDir()
	data := countryFixture(t, "DE")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	defer srv.Close()
	path := filepath.Join(dir, sourceFilename(srv.URL))
	require.NoError(t, os.WriteFile(path, countryFixture(t, "GB"), 0o600))
	old, err := NewMMDBResolver(path)
	require.NoError(t, err)
	defer old.(interface{ Close() error }).Close()
	u := NewMMDBUpdater(dir, []string{srv.URL}, time.Hour, NewMultiResolver())
	updated, ok := u.download(context.Background(), srv.URL)
	require.True(t, ok, "mapped readers and validation must not prevent replacement")
	assertCountry(t, old, "GB")
	next, err := NewMMDBResolver(updated)
	require.NoError(t, err)
	assertCountry(t, next, "DE")
	require.NoError(t, next.(interface{ Close() error }).Close())
	require.NoError(t, old.(interface{ Close() error }).Close())
	require.NoError(t, os.Remove(path))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestMMDBRefreshPreservesPriorityAndFailedSources(t *testing.T) {
	gb, de := countryFixture(t, "GB"), countryFixture(t, "DE")
	var mu sync.Mutex
	failed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/primary" {
			time.Sleep(80 * time.Millisecond)
			mu.Lock()
			fail := failed
			mu.Unlock()
			if fail {
				http.Error(w, "offline", 503)
				return
			}
			_, _ = w.Write(gb)
		} else {
			_, _ = w.Write(de)
		}
	}))
	defer srv.Close()
	target := NewMultiResolver()
	defer target.Close()
	u := NewMMDBUpdater(t.TempDir(), []string{srv.URL + "/primary", srv.URL + "/backup"}, time.Hour, target)
	u.refresh(context.Background())
	require.Equal(t, 2, target.SourceCount())
	assertCountry(t, target, "GB")
	mu.Lock()
	failed = true
	mu.Unlock()
	u.refresh(context.Background())
	require.Equal(t, 2, target.SourceCount())
	assertCountry(t, target, "GB")
}

func TestMMDBInitialBuildUsesConfigurationOrderAndManualFallback(t *testing.T) {
	dir := t.TempDir()
	sources := []string{"https://example.com/a", "https://example.com/b"}
	if sourceFilename(sources[0]) < sourceFilename(sources[1]) {
		sources[0], sources[1] = sources[1], sources[0]
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, sourceFilename(sources[0])), countryFixture(t, "GB"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, sourceFilename(sources[1])), countryFixture(t, "DE"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manual.mmdb"), countryFixture(t, "FR"), 0o600))
	target := NewMultiResolver()
	defer target.Close()
	u := NewMMDBUpdater(dir, sources, time.Hour, target)
	u.InitialBuild()
	assertCountry(t, target, "GB")
	require.Equal(t, 3, target.SourceCount())
}

func TestMMDBRefreshRetainsManualFilesAndDeduplicatesSources(t *testing.T) {
	gb, fr := countryFixture(t, "GB"), countryFixture(t, "FR")
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); _, _ = w.Write(gb) }))
	defer srv.Close()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manual.mmdb"), fr, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "duplicate.mmdb"), gb, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "0123456789.mmdb"), countryFixture(t, "DE"), 0o600))
	target := NewMultiResolver()
	defer target.Close()
	u := NewMMDBUpdater(dir, []string{srv.URL, srv.URL}, time.Hour, target)
	u.refresh(context.Background())
	require.Equal(t, int64(1), calls.Load())
	require.Equal(t, 3, target.SourceCount())
	assertCountry(t, target, "GB")
	u.refresh(context.Background())
	require.Equal(t, 3, target.SourceCount())
}

func TestMMDBRefreshFailureKeepsLastGoodFile(t *testing.T) {
	for _, response := range []string{"http-error", "corrupt"} {
		t.Run(response, func(t *testing.T) {
			backup := countryFixture(t, "DE")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/primary" {
					if response == "http-error" {
						w.WriteHeader(503)
					}
					_, _ = w.Write([]byte("invalid database"))
					return
				}
				_, _ = w.Write(backup)
			}))
			defer srv.Close()
			dir := t.TempDir()
			primary := srv.URL + "/primary"
			path := filepath.Join(dir, sourceFilename(primary))
			data := countryFixture(t, "GB")
			require.NoError(t, os.WriteFile(path, data, 0o600))
			target := NewMultiResolver()
			defer target.Close()
			u := NewMMDBUpdater(dir, []string{primary, srv.URL + "/backup"}, time.Hour, target)
			u.InitialBuild()
			u.refresh(context.Background())
			require.Equal(t, 2, target.SourceCount())
			assertCountry(t, target, "GB")
			cached, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, data, cached)
		})
	}
}

func TestMMDBStopCancelsActiveDownload(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := NewMMDBUpdater(t.TempDir(), []string{srv.URL}, time.Hour, NewMultiResolver())
	go u.Start(ctx)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("download not started")
	}
	stopped := make(chan struct{})
	go func() { u.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(200 * time.Millisecond):
		cancel()
		<-stopped
		t.Fatal("Stop did not cancel the download")
	}
}

type blockedGeoReader struct {
	started, release, closed chan struct{}
	once                     sync.Once
}

func (r *blockedGeoReader) Country(context.Context, string) (string, string, error) {
	r.once.Do(func() { close(r.started) })
	<-r.release
	select {
	case <-r.closed:
		return "", "", errors.New("closed during lookup")
	default:
	}
	return "GB", "", nil
}
func (r *blockedGeoReader) Close() error { close(r.closed); return nil }

func TestMultiCloseWaitsForActiveLookup(t *testing.T) {
	r := &blockedGeoReader{started: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	m := NewMultiResolver(r)
	result := make(chan error, 1)
	go func() { _, _, err := m.Country(context.Background(), "81.2.69.160"); result <- err }()
	<-r.started
	done := make(chan struct{})
	go func() { _ = m.Close(); close(done) }()
	select {
	case <-done:
		close(r.release)
		<-result
		t.Fatal("closed a reader still in use")
	case <-time.After(30 * time.Millisecond):
	}
	close(r.release)
	require.NoError(t, <-result)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not finish")
	}
}

func TestMultiReplaceWaitsForReaderAndCannotReopenAfterClose(t *testing.T) {
	r := &blockedGeoReader{started: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	m := NewMultiResolver(r)
	result := make(chan error, 1)
	go func() { _, _, err := m.Country(context.Background(), "203.0.113.1"); result <- err }()
	<-r.started
	next := &stubResolver{code: "DE"}
	done := make(chan struct{})
	go func() { m.Replace([]Resolver{next}); close(done) }()
	select {
	case <-done:
		close(r.release)
		<-result
		t.Fatal("Replace returned while old reader was still in use")
	case <-time.After(30 * time.Millisecond):
	}
	close(r.release)
	require.NoError(t, <-result)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Replace did not finish")
	}
	assertCountry(t, m, "DE")
	require.NoError(t, m.Close())
	late := &stubResolver{code: "FR"}
	m.Replace([]Resolver{late})
	require.Zero(t, m.SourceCount())
	require.True(t, late.closed)
	require.True(t, next.closed)
}

func TestMMDBStopBeforeStartAndConcurrentStop(t *testing.T) {
	u := NewMMDBUpdater(t.TempDir(), nil, 0, NewMultiResolver())
	u.Stop()
	u.Start(context.Background())
	u.Stop()
	u = NewMMDBUpdater(t.TempDir(), nil, time.Hour, NewMultiResolver())
	go u.Start(context.Background())
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() { defer wg.Done(); u.Stop() }()
	}
	wg.Wait()
}

func BenchmarkMMDBDownloadUnchanged(b *testing.B) {
	data := countryFixture(b, "GB")
	marker := bytes.LastIndex(data, []byte("\xab\xcd\xefMaxMind.com"))
	require.Positive(b, marker)
	data = append(append(append([]byte(nil), data[:marker]...), make([]byte, 8<<20)...), data[marker:]...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	defer srv.Close()
	dir := b.TempDir()
	require.NoError(b, os.WriteFile(filepath.Join(dir, sourceFilename(srv.URL)), data, 0o600))
	u := NewMMDBUpdater(dir, []string{srv.URL}, time.Hour, NewMultiResolver())
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_, ok := u.download(context.Background(), srv.URL)
		require.True(b, ok)
	}
}
