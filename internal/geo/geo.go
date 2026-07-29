// Package geo provides IP → country resolution. A Resolver interface is
// implemented by an optional mmdb-backed resolver (not wired here; the
// constructor returns an error when the file is absent) and an always-available
// online resolver hitting ip-api.com with an in-memory cache.
//
// The HTTP transport is injected so tests can stub it.
package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Resolver maps an IP to its ISO country code and human-readable name.
type Resolver interface {
	Country(ctx context.Context, ip string) (code, name string, err error)
}

// httpResolver calls a JSON IP-info endpoint and caches the results in memory.
// It is the default resolver when no mmdb file is configured.
type httpResolver struct {
	url     string // format string with %s for the IP
	client  *http.Client
	cache   map[string]result
	mu      sync.Mutex
}

// result is a cached resolution outcome.
type result struct {
	code, name string
	err        error
}

// ipAPIResponse models the ip-api.com /json/<ip> response.
type ipAPIResponse struct {
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`
	Status      string `json:"status"`
	Message     string `json:"message"`
}

// NewHTTPResolver returns an online resolver. The urlTemplate must contain a
// single %s which is replaced by the IP. A nil client uses http.DefaultClient.
func NewHTTPResolver(urlTemplate string, timeout time.Duration, client *http.Client) Resolver {
	if client == nil {
		client = http.DefaultClient
	}
	if timeout > 0 {
		client = &http.Client{Timeout: timeout, Transport: client.Transport}
	}
	return &httpResolver{
		url:    urlTemplate,
		client: client,
		cache:  make(map[string]result),
	}
}

// Country resolves the IP via the configured endpoint, caching the result.
func (r *httpResolver) Country(ctx context.Context, ip string) (string, string, error) {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return "", "", fmt.Errorf("empty ip")
	}
	r.mu.Lock()
	if cached, ok := r.cache[ip]; ok {
		r.mu.Unlock()
		return cached.code, cached.name, cached.err
	}
	r.mu.Unlock()

	code, name, err := r.fetch(ctx, ip)
	r.mu.Lock()
	r.cache[ip] = result{code, name, err}
	r.mu.Unlock()
	return code, name, err
}

// fetch performs a single uncached resolution.
func (r *httpResolver) fetch(ctx context.Context, ip string) (string, string, error) {
	url := strings.Replace(r.url, "%s", ip, 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("geo http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", err
	}
	var api ipAPIResponse
	if err := json.Unmarshal(body, &api); err != nil {
		return "", "", fmt.Errorf("geo decode: %w", err)
	}
	if api.Status == "fail" {
		return "", "", fmt.Errorf("geo api: %s", api.Message)
	}
	return strings.ToUpper(api.CountryCode), api.Country, nil
}

// mmdbResolver is a placeholder for the optional offline resolver. The
// constructor returns an error when the file is missing; this keeps the build
// free of a third-party mmdb dependency while preserving the interface.
type mmdbResolver struct{}

// NewMMDBResolver would build an offline resolver from a mmdb file. Until a
// verified mmdb module is selected, this returns an error indicating the file
// is not configured.
func NewMMDBResolver(path string) (Resolver, error) {
	return nil, fmt.Errorf("mmdb not configured: %s", path)
}

// compile-time interface check.
var _ Resolver = (*httpResolver)(nil)
