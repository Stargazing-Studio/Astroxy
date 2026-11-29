package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestExtractionBuildAndLimits(t *testing.T) {
	src, err := build(config.SourceConfig{Name: "page", Type: "subscription", ExtractRegex: `node="([^"]+)"`}, &stubFetcher{body: []byte(`<div node="http://proxy.example:8080"></div><div node="socks5://other.example:1080"></div>`)}, "")
	require.NoError(t, err)
	nodes, err := src.Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, nodes, 2)
	require.Equal(t, "socks5", nodes[1].Scheme)
	for _, pattern := range []string{"(", "a*", "(a)(b)", strings.Repeat("x", 2049)} {
		require.Error(t, model.ValidateExtraction(pattern))
	}
	for _, body := range []string{strings.Repeat("x", (2<<20)+1), strings.Repeat("x ", 10001), "no matches"} {
		_, err = (extractionFetcher{inner: &stubFetcher{body: []byte(body)}, pattern: regexp.MustCompile(`x`)}).Fetch(context.Background(), "https://page.example")
		require.Error(t, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = (extractionFetcher{inner: &stubFetcher{body: []byte("x")}, pattern: regexp.MustCompile(`x`)}).Fetch(ctx, "")
	require.ErrorIs(t, err, context.Canceled)
}

func TestExtractionPreservesAnchorSemantics(t *testing.T) {
	f := extractionFetcher{inner: &stubFetcher{body: []byte("one two three")}, pattern: regexp.MustCompile(`^(\w+)`)}
	body, err := f.Fetch(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, "one\n", string(body))
}

func TestExtractionBoundsHTTPRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(strings.Repeat("x", 3<<20))) }))
	defer server.Close()
	f := extractionFetcher{inner: &HTTPFetcher{Client: server.Client()}, pattern: regexp.MustCompile(`x`)}
	_, err := f.Fetch(context.Background(), server.URL)
	require.ErrorContains(t, err, "2097152 bytes")
}
