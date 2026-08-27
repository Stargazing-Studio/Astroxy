package latency

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// oneSecondNs is one second expressed in nanoseconds, to keep test deltas
// readable.
const oneSecondNs = int64(time.Second)

// round rounds a float to the nearest int (mirrors the production rounding).
func round(f float64) int { return int(math.Round(f)) }

// --- TD-EWMA update -------------------------------------------------------

// TestTDWMAUpdate verifies:
//   - First Record → ewma == latency exactly.
//   - Second Record with a small Δt → ewma between the old and new value.
//   - A Record with a huge Δt → ewma approaches the new value.
func TestTDWMAUpdate(t *testing.T) {
	tbl := NewTable(0, 30*time.Second)

	// First record: ewma = 100ms.
	tbl.Record("www.example.com", 100, 1*oneSecondNs)
	got, ok := tbl.Lookup("www.example.com", 1*oneSecondNs)
	assert.True(t, ok)
	assert.Equal(t, 100, got)

	// Second record 1s later at 200ms: Δt << decay, so ewma should be
	// between 100 and 200 but closer to 100 (since weight ~ exp(-1/30)≈0.967).
	tbl.Record("www.example.com", 200, 2*oneSecondNs)
	got, ok = tbl.Lookup("www.example.com", 2*oneSecondNs)
	assert.True(t, ok)
	assert.Greater(t, got, 100)
	assert.Less(t, got, 200)
	// weight = exp(-1/30) ≈ 0.9672 → ewma ≈ 100*0.9672 + 200*0.0328 ≈ 103.28
	assert.InDelta(t, 103, got, 2)

	// Huge Δt (1h later) at 500ms: weight ≈ 0, ewma ≈ 500.
	tbl.Record("www.example.com", 500, 2*oneSecondNs+3600*oneSecondNs)
	got, ok = tbl.Lookup("www.example.com", 2*oneSecondNs+3600*oneSecondNs)
	assert.True(t, ok)
	assert.InDelta(t, 500, got, 1)
}

// TestTDWMA_Decay verifies the weight at Δt == decayWindow equals exp(-1) and
// the blended ewma matches old*0.368 + new*0.632 within tolerance.
func TestTDWMA_Decay(t *testing.T) {
	decay := 30 * time.Second
	tbl := NewTable(0, decay)

	t0 := int64(10 * time.Second)
	tbl.Record("svc.example.com", 100, t0)

	// Advance exactly one decayWindow at 300ms.
	t1 := t0 + int64(decay)
	tbl.Record("svc.example.com", 300, t1)

	got, ok := tbl.Lookup("svc.example.com", t1)
	assert.True(t, ok)

	want := 100*math.Exp(-1) + 300*(1-math.Exp(-1))
	assert.InDelta(t, want, float64(got), 0.5)
	// Sanity: exp(-1) ≈ 0.367879.
	assert.InDelta(t, 0.367879, math.Exp(-1), 1e-6)
}

// --- LRU eviction --------------------------------------------------------

// TestLRUEviction verifies that exceeding maxRegular evicts the
// least-recently-used key, and the evicted key no longer Lookups.
func TestLRUEviction(t *testing.T) {
	tbl := NewTable(3, 30*time.Second)
	now := int64(0)
	// Use distinct registrable domains so eTLD+1 normalization does not
	// collapse them into one key.
	rec := func(d string) {
		now += oneSecondNs
		tbl.Record(d, 50, now)
	}
	rec("a.example.com")
	rec("b.example.org")
	rec("c.example.net")
	rec("d.example.io") // triggers eviction of a.example.com (oldest)

	_, okA := tbl.Lookup("a.example.com", now)
	assert.False(t, okA, "oldest key should have been evicted")

	for _, k := range []string{"b.example.org", "c.example.net", "d.example.io"} {
		_, ok := tbl.Lookup(k, now)
		assert.True(t, ok, "%s should still be present", k)
	}
}

// TestLRUTouch verifies that Recording an already-present key moves it to
// the MRU position, so a different (older) key is evicted next.
func TestLRUTouch(t *testing.T) {
	tbl := NewTable(3, 30*time.Second)
	now := int64(0)
	// Distinct registrable domains, again to avoid eTLD+1 collapse.
	rec := func(d string) {
		now += oneSecondNs
		tbl.Record(d, 50, now)
	}
	rec("a.example.com")
	rec("b.example.org")
	rec("c.example.net")

	// Touch "a": it becomes MRU.
	rec("a.example.com")
	// Insert a 4th distinct key: the LRU head is now "b", not "a".
	rec("d.example.io")

	_, okA := tbl.Lookup("a.example.com", now)
	assert.True(t, okA, "touched key should not be evicted")

	_, okB := tbl.Lookup("b.example.org", now)
	assert.False(t, okB, "least-recently-used key should have been evicted instead")

	for _, k := range []string{"c.example.net", "d.example.io"} {
		_, ok := tbl.Lookup(k, now)
		assert.True(t, ok, "%s should still be present", k)
	}
}

// --- Authority residency -------------------------------------------------

// TestAuthorityResident verifies that authority domains are not evicted by
// regular-domain LRU churn.
func TestAuthorityResident(t *testing.T) {
	// Use a small authority set for determinism.
	tbl := NewTable(3, 30*time.Second)
	tbl.SetAuthority([]string{"gstatic.com", "cloudflare.com"})

	now := int64(0)
	rec := func(d string, ms int) {
		now += oneSecondNs
		tbl.Record(d, ms, now)
	}

	// Fill the regular LRU well past capacity.
	for i := 0; i < 10; i++ {
		rec("hostN.example.com", 100)
	}

	// Record authority domains.
	rec("www.gstatic.com", 40)
	rec("cloudflare.com", 60)

	// Churn regular again.
	for i := 0; i < 10; i++ {
		rec("hostM.example.org", 120)
	}

	// Both authority entries must still be present and recent.
	got, ok := tbl.Lookup("gstatic.com", now)
	assert.True(t, ok, "authority domain must be resident")
	assert.Greater(t, got, 0)
	got, ok = tbl.Lookup("cloudflare.com", now)
	assert.True(t, ok, "authority domain must be resident")
	assert.Greater(t, got, 0)

	// And IsAuthority agrees.
	assert.True(t, tbl.IsAuthority("gstatic.com"))
	assert.True(t, tbl.IsAuthority("www.cloudflare.com"))
	assert.False(t, tbl.IsAuthority("example.com"))
}

// --- eTLD+1 normalization -----------------------------------------------

// TestETLDPlus1 covers the built-in second-level suffix handling, IPv4
// literals, single-label hosts, and bracketed IPv6.
func TestETLDPlus1(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// Plain two-label domain.
		{"example.com", "example.com"},
		// Single subdomain.
		{"www.example.com", "example.com"},
		// Deep subdomain.
		{"a.b.c.example.com", "example.com"},
		// Two-level suffix → last three labels.
		{"a.b.example.co.uk", "example.co.uk"},
		{"www.example.co.uk", "example.co.uk"},
		{"example.co.uk", "example.co.uk"},
		{"deep.sub.example.com.cn", "example.com.cn"},
		{"host.example.com.au", "example.com.au"},
		{"host.example.gov.uk", "example.gov.uk"},
		{"host.example.ac.jp", "example.ac.jp"},
		// Unknown two-level suffix falls back to last two labels.
		{"a.b.example.zzz", "example.zzz"},
		// Single label / bare host.
		{"localhost", "localhost"},
		// IPv4 dotted-quad returned verbatim.
		{"1.2.3.4", "1.2.3.4"},
		{"192.168.0.1", "192.168.0.1"},
		// Bracketed IPv6 literal returned verbatim.
		{"[::1]", "[::1]"},
		// Empty string.
		{"", ""},
		// Uppercase is lowercased.
		{"WWW.Example.COM", "example.com"},
		// Trailing dot (FQDN root) is stripped.
		{"www.example.com.", "example.com"},
		// Optional port stripped (only a single ':' present).
		{"www.example.com:80", "example.com"},
		// Leading-zero IPv4-like is NOT treated as an IP (falls through
		// to last-two-labels since there are 4 labels but not numeric).
		{"01.02.03.04", "03.04"},
	}
	for _, c := range cases {
		got := eTLDPlus1(c.in)
		assert.Equalf(t, c.want, got, "eTLDPlus1(%q) = %q, want %q", c.in, got, c.want)
	}
}

// --- Staleness -----------------------------------------------------------

// TestLookupStale verifies that a sample older than staleFactor*decayWindow
// is treated as stale and returns ok=false.
func TestLookupStale(t *testing.T) {
	decay := 30 * time.Second
	tbl := NewTable(0, decay)
	t0 := int64(10 * time.Second)
	tbl.Record("svc.example.com", 100, t0)

	// Within the stale threshold: still valid.
	within := t0 + int64(staleFactor*float64(decay)) - oneSecondNs
	got, ok := tbl.Lookup("svc.example.com", within)
	assert.True(t, ok)
	assert.Equal(t, 100, got)

	// Beyond the stale threshold: stale.
	beyond := t0 + int64(staleFactor*float64(decay)) + oneSecondNs
	_, ok = tbl.Lookup("svc.example.com", beyond)
	assert.False(t, ok, "sample past staleFactor*decayWindow should be stale")
}

// --- Authority average ---------------------------------------------------

// TestAverageAuthority verifies the arithmetic mean over all recorded
// authority domains and the zero-record fallback.
func TestAverageAuthority(t *testing.T) {
	tbl := NewTable(0, 30*time.Second)
	tbl.SetAuthority([]string{"gstatic.com", "google.com", "cloudflare.com"})

	// No records → 0.
	assert.Equal(t, 0, tbl.AverageAuthority())

	now := int64(0)
	tbl.Record("gstatic.com", 30, now+1*oneSecondNs)
	tbl.Record("google.com", 60, now+2*oneSecondNs)
	tbl.Record("cloudflare.com", 90, now+3*oneSecondNs)

	// Each authority ewma is its single sample (first Record).
	// Average = (30 + 60 + 90) / 3 = 60.
	assert.Equal(t, 60, tbl.AverageAuthority())
}

// TestAverageComparableAuthorities verifies the simplified implementation
// returns AverageAuthority (and exercises the signature).
func TestAverageComparableAuthorities(t *testing.T) {
	tbl := NewTable(0, 30*time.Second)
	tbl.SetAuthority([]string{"gstatic.com", "google.com"})
	now := int64(time.Second)
	tbl.Record("gstatic.com", 40, now)
	tbl.Record("google.com", 60, now+oneSecondNs)

	want := tbl.AverageAuthority()
	got := tbl.AverageComparableAuthorities("gstatic.com", "google.com", now+2*oneSecondNs)
	assert.Equal(t, want, got)
}

// --- Concurrency ---------------------------------------------------------

// TestConcurrent exercises Record/Lookup under concurrent goroutines to keep
// `-race` happy. It does not assert on values, only on absence of panics and
// data races.
func TestConcurrent(t *testing.T) {
	tbl := NewTable(16, 30*time.Second)
	domains := []string{
		"www.example.com",
		"api.example.com",
		"cdn.example.co.uk",
		"gstatic.com",
		"google.com",
		"host.example.org",
		"1.2.3.4",
		"localhost",
	}
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d := domains[i%len(domains)]
			tbl.Record(d, 50+(i%100), int64(i)*oneSecondNs)
			tbl.Lookup(d, int64(i)*oneSecondNs)
			tbl.IsAuthority(d)
			_ = tbl.AverageAuthority()
			_ = tbl.AverageComparableAuthorities(d, domains[(i+1)%len(domains)], int64(i)*oneSecondNs)
		}(i)
	}
	wg.Wait()
}

// --- Normalization aggregation ------------------------------------------

// TestRecordNormalizesDomain verifies that www.example.com and
// api.example.com aggregate to the same key (example.com) and are mutually
// visible via Lookup.
func TestRecordNormalizesDomain(t *testing.T) {
	tbl := NewTable(0, 30*time.Second)
	now := int64(0)
	tbl.Record("www.example.com", 100, now+oneSecondNs)
	tbl.Record("api.example.com", 200, now+2*oneSecondNs)

	// Both lookups return the same blended value (the second Record won
	// the blend, since the first Record set ewma=100 with lastNs=t1; the
	// second Record at t2 blended 100*w + 200*(1-w) where w≈exp(-1/30)).
	gotWWW, okW := tbl.Lookup("www.example.com", now+2*oneSecondNs)
	gotAPI, okA := tbl.Lookup("api.example.com", now+2*oneSecondNs)
	assert.True(t, okW)
	assert.True(t, okA)
	assert.Equal(t, gotWWW, gotAPI, "subdomains must aggregate to the same key")
	assert.Greater(t, gotWWW, 100, "blend must move toward the newer 200ms sample")
	assert.Less(t, gotWWW, 200, "blend must not exceed the newer sample")
}

// --- SetAuthority -------------------------------------------------------

// TestSetAuthority verifies that SetAuthority replaces the set and drops
// stale authority samples that are no longer authoritative.
func TestSetAuthority(t *testing.T) {
	tbl := NewTable(0, 30*time.Second)
	tbl.SetAuthority([]string{"gstatic.com"})
	now := int64(time.Second)
	tbl.Record("gstatic.com", 50, now)

	_, ok := tbl.Lookup("gstatic.com", now)
	assert.True(t, ok)
	assert.True(t, tbl.IsAuthority("gstatic.com"))

	// Replace; gstatic.com is no longer authoritative.
	tbl.SetAuthority([]string{"google.com"})
	assert.False(t, tbl.IsAuthority("gstatic.com"))
	assert.True(t, tbl.IsAuthority("google.com"))

	// The old authority sample must have been dropped.
	_, ok = tbl.Lookup("gstatic.com", now)
	assert.False(t, ok, "former authority sample should be dropped on set rotation")
}
