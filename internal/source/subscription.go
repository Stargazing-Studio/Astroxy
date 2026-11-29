// This file implements the subscription fetcher for external subscription
// blobs (v2ray base64 or Clash YAML) plus ParseSubscription, which
// auto-detects the format. It is used by the /api/sub/merge endpoint to import
// a remote subscription on demand. The SSRF guard (entry.IsBlockedURL) is
// applied by the caller before this fetcher is invoked AND re-applied on every
// redirect the client follows, so a 302 to an internal address is blocked.
package source

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

type Subscription struct {
	Name_, URL, Scheme string
	Fetcher            Fetcher
}

func (s *Subscription) Name() string { return s.Name_ }

func (s *Subscription) Fetch(ctx context.Context) ([]model.RawProxy, error) {
	if s.Fetcher == nil {
		return nil, ErrNoFetcher
	}
	body, err := s.Fetcher.Fetch(ctx, s.URL)
	if err != nil {
		return nil, err
	}
	nodes, err := parseSubscription(body, s.Name_, s.Scheme)
	if err == nil && len(nodes) == 0 && len(bytes.TrimSpace(body)) > 0 {
		err = fmt.Errorf("subscription contains no supported nodes; check the URL and format")
	}
	return nodes, err
}

// maxSubscriptionBytes caps a fetched subscription body at 10 MiB. External
// subscriptions are untrusted and can be hostile (a 2 GiB blob would OOM the
// process); the cap is well above any real subscription (~thousands of nodes
// ≈ a few hundred KiB) while bounding worst-case memory use.
const maxSubscriptionBytes int64 = 10 * 1024 * 1024

// SubscriptionFetcher is a Fetcher implementation tuned for fetching external
// subscription blobs (v2ray base64 or Clash YAML) from arbitrary URLs. It
// differs from HTTPFetcher in two ways:
//
//   - It bounds the response body via io.LimitReader so a hostile or
//     misconfigured upstream cannot exhaust the process's memory.
//   - It applies a hard fetch timeout so a hanging source cannot stall the
//     /api/sub/merge request.
//   - Its CheckRedirect re-runs entry.IsBlockedURL on every redirect target,
//     blocking 302-to-intranet SSRF bypasses.
//
// The resulting body is then parsed by ParseV2Base64 or ParseClashYAML via
// ParseSubscription, which auto-detects the format. The initial SSRF guard
// (entry.IsBlockedURL) is applied by the caller before this Fetcher is
// invoked; this type extends the guard to each redirect hop.
type SubscriptionFetcher struct {
	// Client is the http.Client used for the fetch. When nil, a default
	// client with a 30s timeout is used.
	Client *http.Client
	// UserAgent is sent as the User-Agent header (some subscription backends
	// reject empty/clash UA strings).
	UserAgent string
	// Timeout caps the whole fetch. Zero falls back to 30s.
	Timeout time.Duration
}

// Fetch downloads the subscription body at url, enforcing the 10 MiB size cap
// and fetch timeout. It is the Fetcher interface implementation handed to
// the source adapters.
func (f *SubscriptionFetcher) Fetch(ctx context.Context, url string) ([]byte, error) {
	client := f.Client
	if client == nil {
		client = &http.Client{
			Transport: (&netguard.Policy{}).Transport(),
			Timeout:   30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if err := entry.IsBlockedURL(req.URL.String()); err != nil {
					return err
				}
				if len(via) >= 10 {
					return errTooManyRedirects
				}
				return nil
			},
		}
	}
	if f.Timeout > 0 {
		client.Timeout = f.Timeout
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if f.UserAgent != "" {
		req.Header.Set("User-Agent", f.UserAgent)
	}
	// Some subscription backends gate on the "Accept" header; sending clash + yaml
	// hints we want the node list rather than an HTML landing page.
	req.Header.Set("Accept", "application/x-yaml, text/yaml, text/plain, */*")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("fetch %s: status %d", url, resp.StatusCode)
	}
	// io.LimitReader.Read returns EOF at the cap; reading one byte past the cap
	// lets us detect a too-large body (otherwise a 10 MiB subscription that is
	// exactly 10 MiB would be silently truncated to a valid-looking but
	// partial parse). We read at cap+1; if we got that many bytes, the body is
	// over the limit and we reject it rather than emit a truncated node list.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fetch %s: read body: %w", url, err)
	}
	if int64(len(body)) > maxSubscriptionBytes {
		return nil, fmt.Errorf("fetch %s: body exceeds %d bytes", url, maxSubscriptionBytes)
	}
	return body, nil
}

// ParseSubscription detects Clash, GeoNode JSON, URI lists and host:port lists,
// with an optional outer base64 layer.
func ParseSubscription(body []byte, sourceName string) ([]model.RawProxy, error) {
	return parseSubscription(body, sourceName, model.SchemeHTTP)
}

func parseSubscription(body []byte, sourceName, defaultScheme string) ([]model.RawProxy, error) {
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte{0xef, 0xbb, 0xbf}))
	if decoded, err := decodeBase64(body); err == nil {
		body = bytes.TrimSpace(decoded)
	}
	if looksLikeClashYAML(body) {
		return ParseClashYAML(body, sourceName)
	}
	if bytes.HasPrefix(body, []byte("{")) {
		return ParseGeoNode(body)
	}
	return ParseList(string(body), defaultScheme, sourceName), nil
}

// looksLikeClashYAML reports whether body resembles a Clash/Mihomo subscription
// YAML. It checks for a "proxies:" key at the start of a line within the first
// 4 KiB — a cheap, no-allocation heuristic that avoids a full yaml.Unmarshal.
func looksLikeClashYAML(body []byte) bool {
	// Only scan the head of the document; the proxies key is conventionally at
	// or near the top, and scanning a 10 MiB body byte-by-byte is wasteful.
	limit := len(body)
	if limit > 4096 {
		limit = 4096
	}
	// A document that begins with "proxies:" or has a line starting with
	// "proxies:" is almost certainly a Clash YAML. We deliberately do not
	// accept the "proxy-groups:" line as a trigger — a subscription that
	// omits "proxies:" is not parseable by our Clash parser anyway.
	if hasLinePrefix(body[:limit], "proxies:") {
		return true
	}
	return false
}

// hasLinePrefix reports whether any line in body starts with prefix (after
// optional leading whitespace). It avoids allocating a full string split.
func hasLinePrefix(body []byte, prefix string) bool {
	pref := []byte(prefix)
	start := 0
	for start <= len(body) {
		end := start
		for end < len(body) && body[end] != '\n' {
			end++
		}
		line := body[start:end]
		// Trim leading spaces/tabs only (cheap, no strings.Fields allocation).
		i := 0
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i+len(pref) <= len(line) && strings.HasPrefix(string(line[i:]), prefix) {
			return true
		}
		if end >= len(body) {
			break
		}
		start = end + 1
	}
	return false
}

// FetchSubscription fetches a single subscription URL via fetcher and parses it
// with ParseSubscription. It is a thin convenience so the api package does not
// have to import the parsing heuristics directly. The caller MUST have already
// validated the initial URL with entry.IsBlockedURL (SSRF guard). Redirect
// targets are re-validated by SubscriptionFetcher's CheckRedirect — but other
// Fetcher implementations do not, so callers passing a custom fetcher remain
// responsible for redirect safety.
func FetchSubscription(ctx context.Context, fetcher Fetcher, url string) ([]model.RawProxy, error) {
	body, err := fetcher.Fetch(ctx, url)
	if err != nil {
		return nil, err
	}
	return ParseSubscription(body, url)
}
