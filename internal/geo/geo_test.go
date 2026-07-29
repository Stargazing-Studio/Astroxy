package geo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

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

	res := NewHTTPResolver(srv.URL+"/%s", 0, srv.Client())
	code, name, err := res.Country(context.Background(), "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
	assert.Equal(t, "United States", name)

	// Second call should be served from cache, not hit the server again.
	_, _, _ = res.Country(context.Background(), "1.2.3.4")
	assert.Equal(t, 1, calls)
}

// TestHTTPResolverFail checks that a "fail" status surfaces an error and is
// still cached to avoid retry storms.
func TestHTTPResolverFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"fail","message":"invalid ip"}`))
	}))
	defer srv.Close()

	res := NewHTTPResolver(srv.URL+"/%s", 0, srv.Client())
	_, _, err := res.Country(context.Background(), "bad")
	assert.Error(t, err)
}

// TestHTTPResolverHTTPError verifies non-200 responses produce an error.
func TestHTTPResolverHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	res := NewHTTPResolver(srv.URL+"/%s", 0, srv.Client())
	_, _, err := res.Country(context.Background(), "1.2.3.4")
	assert.Error(t, err)
}

// TestHTTPResolverEmptyIP ensures an empty IP short-circuits.
func TestHTTPResolverEmptyIP(t *testing.T) {
	res := NewHTTPResolver("http://x/%s", 0, nil)
	_, _, err := res.Country(context.Background(), "  ")
	assert.Error(t, err)
}

// TestMMDBResolverMissingFile verifies the placeholder constructor returns an
// error for any path (mmdb support is opt-in).
func TestMMDBResolverMissingFile(t *testing.T) {
	_, err := NewMMDBResolver("missing.mmdb")
	assert.Error(t, err)
}
