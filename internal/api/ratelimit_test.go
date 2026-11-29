package api

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// newTestLimiter builds a limiter with a fake clock for deterministic tests.
func newTestLimiter(t *testing.T, rate float64, burst int) (*ipLimiter, *fakeClock) {
	t.Helper()
	clock := newFakeClock()
	return newIPLimiter(rate, burst, clock.now), clock
}

// fakeClock is a controllable clock for deterministic limiter tests.
type fakeClock struct {
	mu   sync.Mutex
	nowT time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{nowT: time.Unix(1_700_000_000, 0)}
}

func (f *fakeClock) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nowT
}

func (f *fakeClock) advance(d time.Duration) {
	f.mu.Lock()
	f.nowT = f.nowT.Add(d)
	f.mu.Unlock()
}

func TestIPLimiterDisabled(t *testing.T) {
	// rate <= 0 disables the limiter; everything is allowed and no buckets
	// are tracked.
	l, _ := newTestLimiter(t, 0, 10)
	for i := 0; i < 100; i++ {
		ok, retry := l.Allow("1.2.3.4")
		if !ok {
			t.Fatalf("disabled limiter rejected request %d (retry=%v)", i, retry)
		}
	}
	if l.Len() != 0 {
		t.Fatalf("disabled limiter should not track buckets, got %d", l.Len())
	}
}

func TestIPLimiterBurstThenRefill(t *testing.T) {
	// 1 token/sec, burst 2: first two requests pass, third is denied, then a
	// 1s wait refills exactly one token.
	l, clock := newTestLimiter(t, 1.0, 2)
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("1.2.3.4"); !ok {
			t.Fatalf("request %d within burst should pass", i)
		}
	}
	if ok, retry := l.Allow("1.2.3.4"); ok {
		t.Fatalf("third request should be denied (retry=%v)", retry)
	}
	clock.advance(time.Second)
	if ok, _ := l.Allow("1.2.3.4"); !ok {
		t.Fatalf("request after 1s refill should pass")
	}
}

func TestIPLimiterPerIPSeparate(t *testing.T) {
	// Buckets are per-IP; draining one IP's bucket must not affect another.
	l, _ := newTestLimiter(t, 1.0, 1)
	if ok, _ := l.Allow("1.1.1.1"); !ok {
		t.Fatalf("first 1.1.1.1 request should pass")
	}
	// Drain 1.1.1.1 a few times (denied, but should not affect 2.2.2.2).
	for i := 0; i < 3; i++ {
		_, _ = l.Allow("1.1.1.1")
	}
	// A different IP still has its full burst.
	if ok, _ := l.Allow("2.2.2.2"); !ok {
		t.Fatalf("2.2.2.2 should pass (separate bucket)")
	}
}

func TestIPLimiterPrune(t *testing.T) {
	l, clock := newTestLimiter(t, 1.0, 5)
	l.Allow("1.1.1.1")
	l.Allow("2.2.2.2")
	if l.Len() != 2 {
		t.Fatalf("expected 2 buckets, got %d", l.Len())
	}
	// Advance past idleTTL (1h) and prune.
	clock.advance(2 * time.Hour)
	l.prune()
	if l.Len() != 0 {
		t.Fatalf("expected pruned buckets, got %d", l.Len())
	}
}

func TestIPLimiterRetryAfterCalc(t *testing.T) {
	// With rate=2/s and burst=1, after draining the bucket the retry-after
	// should be ~0.5s (need 1 token at 2/s).
	l, clock := newTestLimiter(t, 2.0, 1)
	if ok, _ := l.Allow("1.1.1.1"); !ok {
		t.Fatalf("first request should pass")
	}
	ok, retry := l.Allow("1.1.1.1")
	if ok {
		t.Fatalf("second request should be denied")
	}
	// retry should be roughly 500ms.
	if retry < 400*time.Millisecond || retry > 600*time.Millisecond {
		t.Fatalf("retry-after %v not within expected ~500ms", retry)
	}
	clock.advance(retry)
	if ok, _ := l.Allow("1.1.1.1"); !ok {
		t.Fatalf("request after retry-after window should pass")
	}
}

func TestRateLimitMiddlewareAllows(t *testing.T) {
	s := &Server{}
	lim, _ := newTestLimiter(t, 5.0, 10)
	called := false
	h := s.rateLimitMiddleware(lim)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/distribute", nil)
	req.RemoteAddr = "1.2.3.4:5555"
	h.ServeHTTP(rec, req)
	if !called {
		t.Fatalf("handler not called when under limit")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}

func TestRateLimitMiddleware429(t *testing.T) {
	s := &Server{}
	lim, _ := newTestLimiter(t, 1.0, 1)
	h := s.rateLimitMiddleware(lim)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/api/distribute", nil)
	req.RemoteAddr = "9.9.9.9:1"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request should pass, got %d", rec1.Code)
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request should be 429, got %d", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatalf("Retry-After header missing on 429")
	}
}

func TestRateLimitMiddlewareDisabledPassesThrough(t *testing.T) {
	s := &Server{}
	lim, _ := newTestLimiter(t, 0, 10) // disabled
	called := false
	h := s.rateLimitMiddleware(lim)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/distribute", nil)
	for i := 0; i < 50; i++ {
		h.ServeHTTP(rec, req)
	}
	if !called {
		t.Fatalf("disabled limiter should pass through")
	}
}

func TestRateLimitMiddlewareNilLimiter(t *testing.T) {
	s := &Server{}
	called := false
	h := s.rateLimitMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/distribute", nil)
	h.ServeHTTP(rec, req)
	if !called {
		t.Fatalf("nil limiter should pass through")
	}
}
