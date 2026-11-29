package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestFetchRequiresExplicitPrivatePermission(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.Write([]byte("fixture")) }))
	defer srv.Close()
	_, err := NewHTTPFetcher("test").Fetch(context.Background(), srv.URL)
	require.ErrorIs(t, err, netguard.ErrDenied)
	require.Zero(t, requests.Load())
	p, err := netguard.New([]string{"127.0.0.1/32"})
	require.NoError(t, err)
	fetcher := NewHTTPFetcher("test", p)
	defer fetcher.Client.CloseIdleConnections()
	body, err := fetcher.Fetch(context.Background(), srv.URL)
	require.NoError(t, err)
	require.Equal(t, "fixture", string(body))
	require.Equal(t, int32(1), requests.Load())
}

func TestFetchRedirectCannotEscapePermission(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.2/secret", http.StatusFound)
	}))
	defer srv.Close()
	p, _ := netguard.New([]string{"127.0.0.1/32"})
	fetcher := NewHTTPFetcher("test", p)
	defer fetcher.Client.CloseIdleConnections()
	_, err := fetcher.Fetch(context.Background(), srv.URL)
	require.ErrorIs(t, err, netguard.ErrDenied)
}
