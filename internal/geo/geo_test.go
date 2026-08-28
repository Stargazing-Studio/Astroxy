package geo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHTTPResolverSuccess serves a stub ip-api.com response and verifies
// country code/name are returned and cached.
func TestHTTPResolverSuccess(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()

	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()))
	code, name, err := res.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
	assert.Equal(t, "United States", name)

	// Second call should be served from cache, not hit the server again.
	_, _, _ = res.Country(context.Background(), "1.2.3.4")
	assert.Equal(t, 1, calls)
}

// TestHTTPResolverFail checks that a "fail" status surfaces an error.
func TestHTTPResolverFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"fail","message":"invalid ip"}`))
	}))
	defer srv.Close()

	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()))
	_, _, err := res.Country(context.Background(), "bad")
	assert.Error(t, err)
}

// TestHTTPResolverDoesNotCacheErrors verifies that a transient failure (e.g.
// ip-api.com returning 429) is retried on the next call rather than being
// cached for the process lifetime — the original bug blanked a node's country
// forever after one rate-limited response.
func TestHTTPResolverDoesNotCacheErrors(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests) // simulate rate limit
			return
		}
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()

	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()), WithResolverCacheTTL(time.Minute))
	// First call fails (429).
	_, _, err := res.Country(context.Background(), "1.2.3.4")
	assert.Error(t, err)
	// Second call must NOT be served a cached error — it hits the server again
	// and this time succeeds.
	code, name, err := res.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
	assert.Equal(t, "United States", name)
	assert.Equal(t, 2, calls, "failed lookup must be retried, not cached")
}

// TestHTTPResolverHTTPError verifies non-200 responses produce an error.
func TestHTTPResolverHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	res := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client()))
	_, _, err := res.Country(context.Background(), "1.2.3.4")
	assert.Error(t, err)
}

// TestHTTPResolverEmptyIP ensures an empty IP short-circuits.
func TestHTTPResolverEmptyIP(t *testing.T) {
	res := NewHTTPResolver("http://x/%s")
	_, _, err := res.Country(context.Background(), "  ")
	assert.Error(t, err)
}

// TestMMDBResolverMissingFile verifies the constructor returns a clear error
// when the MMDB file is absent, so callers can fall back to the online
// resolver. No real MMDB is bundled (licensing).
func TestMMDBResolverMissingFile(t *testing.T) {
	_, err := NewMMDBResolver("missing.mmdb")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
}

// TestMMDBResolverEmptyPath verifies the constructor rejects an empty path
// without touching the filesystem.
func TestMMDBResolverEmptyPath(t *testing.T) {
	_, err := NewMMDBResolver("")
	assert.Error(t, err)
}

// TestMMDBResolverInvalidFile verifies that a non-MMDB file produces a clear
// open error rather than a silent stub.
func TestMMDBResolverInvalidFile(t *testing.T) {
	dir := t.TempDir()
	f := dir + "/not-mmdb.bin"
	require.NoError(t, os.WriteFile(f, []byte("not a real mmdb"), 0o644))
	_, err := NewMMDBResolver(f)
	assert.Error(t, err)
}
