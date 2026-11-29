package api

import (
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
)

// ipLimiter is a per-IP token-bucket rate limiter with no external
// dependencies. It is used to protect the /distribute read surface from a
// single client scraping it in a tight loop, which is the read path most
// exposed to abusive polling.
//
// The bucket key MUST be derived from the raw TCP RemoteAddr
// (auth.ClientIPFromRequest), never from X-Forwarded-For — the latter is
// trivially spoofable and would let an attacker rotate buckets to evade the
// limit. main.go / the Server wires the RemoteAddr-derived key; this struct
// is transport-agnostic and just buckets on whatever string it is handed.
//
// A rate of 0 disables the limiter entirely (Allow returns true for
// everything) so an operator can turn the limit off via config without
// rebuilding. A burst <= 0 is clamped to 1 so the limiter cannot reject
// everything by accident.
type ipLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64       // tokens added per second per IP; <= 0 disables
	burst   float64       // max tokens per IP
	idleTTL time.Duration // remove a bucket after this long idle
	now     func() time.Time
}

// bucket is one per-IP token bucket.
type bucket struct {
	tokens float64
	last   time.Time
}

// newIPLimiter constructs a limiter. rate is tokens/sec; burst is the max
// accumulated tokens. A rate <= 0 disables the limiter (Allow always true).
// burst <= 0 is clamped to 1.
func newIPLimiter(rate float64, burst int, now func() time.Time) *ipLimiter {
	if now == nil {
		now = time.Now
	}
	l := &ipLimiter{
		buckets: make(map[string]*bucket),
		rate:    rate,
		idleTTL: time.Hour,
		now:     now,
	}
	if burst <= 0 {
		l.burst = 1
	} else {
		l.burst = float64(burst)
	}
	return l
}

// Allow reports whether a request from ip is permitted. When permitted it
// consumes one token. When denied it returns the duration until the bucket
// will have enough for one request (for the Retry-After header). A disabled
// limiter (rate <= 0) always permits.
func (l *ipLimiter) Allow(ip string) (ok bool, retryAfter time.Duration) {
	if l == nil || l.rate <= 0 {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, exists := l.buckets[ip]
	if !exists {
		// New bucket starts full so a first-time client is not penalized.
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[ip] = b
	} else {
		// Refill proportional to elapsed time, capped at burst.
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * l.rate
			if b.tokens > l.burst {
				b.tokens = l.burst
			}
			b.last = now
		}
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	// Not enough tokens: compute when one will be available.
	needed := 1 - b.tokens
	wait := time.Duration(needed / l.rate * float64(time.Second))
	if wait <= 0 {
		wait = time.Second
	}
	return false, wait
}

// prune removes buckets idle for longer than idleTTL. Called periodically by
// the background sweeper so a long-lived limiter does not leak memory for
// one-off clients. Safe to call concurrently with Allow.
func (l *ipLimiter) prune() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for ip, b := range l.buckets {
		if now.Sub(b.last) > l.idleTTL {
			delete(l.buckets, ip)
		}
	}
}

// Len reports the number of tracked buckets (for tests / diagnostics).
func (l *ipLimiter) Len() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// startSweeper launches a background goroutine that prunes idle buckets every
// sweepInterval. It stops when the stop channel is closed. The sweeper is
// best-effort — if it never runs the only cost is the map retaining idle
// buckets, which is bounded by the number of distinct client IPs seen.
func (l *ipLimiter) startSweeper(stop <-chan struct{}, sweepInterval time.Duration) {
	if l == nil || l.rate <= 0 || sweepInterval <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(sweepInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				l.prune()
			}
		}
	}()
}

// errRateLimited is the stable error used for the 429 envelope so tests can
// assert on its text.
var errRateLimited = errors.New("rate limit exceeded")

// rateLimitMiddleware returns a middleware that enforces the per-IP rate
// limit. When the limit is exceeded it responds 429 with a Retry-After header
// and a JSON error envelope, mirroring the auth rate-limiter's response
// shape so clients can handle both the same way. When the limiter is disabled
// (rate <= 0) the middleware is a no-op pass-through.
//
// The client IP is extracted with auth.ClientIPFromRequest — the raw
// RemoteAddr — so the bucket key is unspoofable from the application layer.
func (s *Server) rateLimitMiddleware(limiter *ipLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil || limiter.rate <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			ip := auth.ClientIPFromRequest(r)
			ok, retry := limiter.Allow(ip)
			if !ok {
				// Retry-After is in whole seconds (RFC 7231). Round up so a
				// sub-second wait still tells the client to wait 1s, not 0.
				seconds := int(retry/time.Second) + 1
				if seconds <= 0 {
					seconds = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(seconds))
				writeError(w, http.StatusTooManyRequests, errRateLimited)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
