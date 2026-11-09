// Package latency implements a per-node per-domain TD-EWMA latency table
// backed only by the Go standard library.
//
// Design (see docs/RESIN_BORROW_NOTES.md §2 第 5 条 / §3 Worktree 2):
//
//   - Each [Table] instance belongs to a single node. The caller (the entry
//     integration phase) keeps one Table per NodeEntry; this package only
//     implements the single-Table primitive.
//   - Samples are aggregated by **eTLD+1** (see [eTLDPlus1]) so that
//     "www.example.com" and "api.example.com" share one entry.
//   - The EWMA is time-decayed: weight = exp(-Δt / decayWindow), so a fresh
//     sample dominates after a long gap and old samples fade out.
//   - **Authority** domains (default gstatic.com / google.com / cloudflare.com
//     / github.com, matching Resin) are resident: they never participate in
//     LRU eviction and are tracked in a separate map. Their average feeds the
//     P2C scoring third-level fallback.
//   - **Regular** domains live in an LRU-bounded map (default 256). When the
//     map is full the least-recently-touched key is evicted on insert.
//
// Concurrency: every API is guarded by a single sync.Mutex. A per-node Table
// is touched at most a few thousand times per second, so a plain mutex is
// ample and keeps the implementation dependency-free.
//
// eTLD+1 simplification: rather than vendoring golang.org/x/net/publicsuffix
// (a non-stdlib dependency), [eTLDPlus1] uses a small built-in set of common
// two-level suffixes (co.uk, com.cn, ...). When the host ends with one of
// those, the last three labels are returned; otherwise the last two. This
// covers the vast majority of real-world hosts without a dependency; edge
// cases (new/exotic eTLDs) degrade to last-two-labels, which is still a
// usable aggregation key.
package latency

import (
	"math"
	"sync"
	"time"
)

// Default values applied when callers pass zero/negative arguments.
const (
	defaultMaxRegular  = 256
	defaultDecayWindow = 30 * time.Second
)

// DefaultAuthorities is the built-in authority set, matching Resin's
// gstatic / google / cloudflare / github.
var DefaultAuthorities = []string{
	"gstatic.com",
	"google.com",
	"cloudflare.com",
	"github.com",
}

// staleFactor defines the staleness threshold: a sample older than
// staleFactor*decayWindow is treated as stale by [Table.Lookup] and returns
// ok=false. Resin uses the same 5x factor.
const staleFactor = 5.0

// entry is a single per-domain TD-EWMA record stored in the regular map.
type entry struct {
	ewma   float64 // current TD-EWMA value, in milliseconds
	lastNs int64   // nanosecond timestamp of the most recent Record
}

// nodeKey identifies a node's egress identity for per-node latency samples.
// egressIP is included so a node whose exit IP changes (or two nodes sharing a
// host) do not blend samples; it may be empty when the exit IP is unknown.
type nodeKey struct {
	nodeID   string
	egressIP string
}

// nodeDomainKey is the storage key for a per-node per-domain sample.
type nodeDomainKey struct {
	node   nodeKey
	domain string
}

// Table is a single node's per-domain TD-EWMA latency table.
//
// Authority domains are resident (never evicted); regular domains are kept in
// an LRU-bounded map capped at maxRegular.
type Table struct {
	mu         sync.Mutex
	regular    map[string]*entry // regular domain → latency entry
	regularLRU []string          // LRU order, front = least-recently-used
	authority  map[string]int    // authority domain → ewma ms (resident, public-facing)
	// byNode holds the per-node per-domain TD-EWMA samples that give routing a
	// node dimension: two candidates for the same domain have their OWN record
	// instead of sharing one node-less value. nodeLRU bounds it like regularLRU.
	byNode  map[nodeDomainKey]*entry
	nodeLRU []nodeDomainKey
	// authorityLast tracks the lastNs for each authority domain so the
	// TD-EWMA decay can be computed. It mirrors the keys of authority and is
	// not part of the public API; the spec's authority map stores only the
	// rounded ewma so AverageAuthority can sum ints directly.
	authorityLast map[string]int64
	authSet       map[string]struct{}
	maxRegular    int
	decaySecs     float64 // decay window in seconds, for exp(-Δt/window)
}

// NewTable creates a latency table.
//
// maxRegular <= 0 selects [defaultMaxRegular] (256). decayWindow <= 0 selects
// [defaultDecayWindow] (30s). The default authority set
// ([DefaultAuthorities]) is installed; call [Table.SetAuthority] afterwards
// to override.
func NewTable(maxRegular int, decayWindow time.Duration) *Table {
	if maxRegular <= 0 {
		maxRegular = defaultMaxRegular
	}
	if decayWindow <= 0 {
		decayWindow = defaultDecayWindow
	}
	t := &Table{
		regular:       make(map[string]*entry),
		regularLRU:    make([]string, 0, maxRegular),
		authority:     make(map[string]int),
		authorityLast: make(map[string]int64),
		authSet:       make(map[string]struct{}, len(DefaultAuthorities)),
		byNode:        make(map[nodeDomainKey]*entry),
		nodeLRU:       make([]nodeDomainKey, 0, maxRegular),
		maxRegular:    maxRegular,
		decaySecs:     decayWindow.Seconds(),
	}
	t.SetAuthority(DefaultAuthorities)
	return t
}

// SetAuthority replaces the authority set. Domains are normalized via
// [eTLDPlus1] before comparison so callers may pass either a bare eTLD+1
// ("example.com") or a subdomain ("www.example.com"); both map to the same
// authority key. Existing authority samples for domains no longer in the set
// are dropped. Passing an empty slice clears the authority set.
//
// The input slice is not retained.
func (t *Table) SetAuthority(domains []string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.authSet = make(map[string]struct{}, len(domains))
	for _, d := range domains {
		t.authSet[eTLDPlus1(d)] = struct{}{}
	}
	// Drop authority samples that are no longer authoritative.
	for k := range t.authority {
		if _, ok := t.authSet[k]; !ok {
			delete(t.authority, k)
			delete(t.authorityLast, k)
		}
	}
}

// IsAuthority reports whether domain (after eTLD+1 normalization) is an
// authority domain for this table.
func (t *Table) IsAuthority(domain string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.authSet[eTLDPlus1(domain)]
	return ok
}

// Record updates the TD-EWMA for domain.
//
// The domain is normalized to its eTLD+1 before being stored, so subdomains
// of the same registrable suffix share one record. nowNs is a nanosecond
// timestamp the caller injects (tests pass fixed values; production passes
// time.Now().UnixNano()).
//
// TD-EWMA update:
//
//	Δt = (nowNs - lastNs) / 1e9 seconds
//	weight = exp(-Δt / decayWindow)        // 0 on first record
//	newEwma = oldEwma*weight + latencyMs*(1-weight)
//
// Authority domains are written to the resident authority map; regular
// domains go through the LRU (touch moves the key to the tail; a new key
// that would exceed maxRegular evicts the LRU head).
func (t *Table) Record(domain string, latencyMs int, nowNs int64) {
	key := eTLDPlus1(domain)

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, auth := t.authSet[key]; auth {
		t.recordAuthorityLocked(key, latencyMs, nowNs)
		return
	}
	t.recordRegularLocked(key, latencyMs, nowNs)
}

// recordAuthorityLocked applies the TD-EWMA update for an authority domain.
// Authority entries are resident (never evicted); the rounded ewma lives in
// t.authority for AverageAuthority, and the raw lastNs lives in
// t.authorityLast to drive the decay math on the next Record.
func (t *Table) recordAuthorityLocked(key string, latencyMs int, nowNs int64) {
	lastNs, hadPrev := t.authorityLast[key]
	var newEwma float64
	if !hadPrev {
		newEwma = float64(latencyMs)
	} else {
		weight := decayWeight(lastNs, nowNs, t.decaySecs)
		newEwma = float64(t.authority[key])*weight + float64(latencyMs)*(1-weight)
	}
	t.authority[key] = int(math.Round(newEwma))
	t.authorityLast[key] = nowNs
}

// recordRegularLocked applies the TD-EWMA update for a regular domain and
// maintains the LRU order.
func (t *Table) recordRegularLocked(key string, latencyMs int, nowNs int64) {
	if e, ok := t.regular[key]; ok {
		// Touch: move key to LRU tail, then update.
		t.lruTouchLocked(key)
		weight := decayWeight(e.lastNs, nowNs, t.decaySecs)
		e.ewma = e.ewma*weight + float64(latencyMs)*(1-weight)
		e.lastNs = nowNs
		return
	}
	// New key. Evict the LRU head if at capacity.
	if len(t.regular) >= t.maxRegular {
		if len(t.regularLRU) > 0 {
			head := t.regularLRU[0]
			delete(t.regular, head)
			t.regularLRU = t.regularLRU[1:]
		}
	}
	t.regular[key] = &entry{ewma: float64(latencyMs), lastNs: nowNs}
	t.regularLRU = append(t.regularLRU, key)
}

// lruTouchLocked moves key to the tail of regularLRU (most-recently-used).
// Caller must hold t.mu.
func (t *Table) lruTouchLocked(key string) {
	for i, k := range t.regularLRU {
		if k == key {
			// Remove and re-append.
			t.regularLRU = append(t.regularLRU[:i], t.regularLRU[i+1:]...)
			t.regularLRU = append(t.regularLRU, key)
			return
		}
	}
}

// Lookup returns the current TD-EWMA (rounded to the nearest millisecond) for
// the eTLD+1-normalized domain. ok is false if the domain has never been
// recorded, or if the last sample is stale (Δt > staleFactor*decayWindow).
//
// Lookup does not mutate the LRU; it is read-only.
func (t *Table) Lookup(domain string, nowNs int64) (int, bool) {
	key := eTLDPlus1(domain)

	t.mu.Lock()
	defer t.mu.Unlock()

	// Authority entries are checked first; they never live in regular.
	if ewma, ok := t.authority[key]; ok {
		if lastNs, had := t.authorityLast[key]; had {
			if isStaleLocked(lastNs, nowNs, t.decaySecs) {
				return 0, false
			}
		}
		return ewma, true
	}

	e, ok := t.regular[key]
	if !ok {
		return 0, false
	}
	if isStaleLocked(e.lastNs, nowNs, t.decaySecs) {
		return 0, false
	}
	return int(math.Round(e.ewma)), true
}

// RecordLatency updates the per-node per-domain TD-EWMA for (nodeID, egressIP,
// domain). This is the node-dimension sample the routing layer scores against:
// keying by node (and egress IP) lets two candidates for the same domain carry
// their own measured handshake time, instead of all reading one shared value.
// nodeID is required; an empty node ID is a no-op.
func (t *Table) RecordLatency(nodeID, egressIP, domain string, latencyMs int, nowNs int64) {
	if nodeID == "" || domain == "" {
		return
	}
	key := nodeDomainKey{node: nodeKey{nodeID: nodeID, egressIP: egressIP}, domain: eTLDPlus1(domain)}

	t.mu.Lock()
	defer t.mu.Unlock()

	if e, ok := t.byNode[key]; ok {
		t.nodeLRUTouchLocked(key)
		weight := decayWeight(e.lastNs, nowNs, t.decaySecs)
		e.ewma = e.ewma*weight + float64(latencyMs)*(1-weight)
		e.lastNs = nowNs
		return
	}
	if len(t.byNode) >= t.maxRegular {
		if len(t.nodeLRU) > 0 {
			head := t.nodeLRU[0]
			delete(t.byNode, head)
			t.nodeLRU = t.nodeLRU[1:]
		}
	}
	t.byNode[key] = &entry{ewma: float64(latencyMs), lastNs: nowNs}
	t.nodeLRU = append(t.nodeLRU, key)
}

// LookupForNode returns the per-node per-domain TD-EWMA for (nodeID, egressIP,
// domain). ok is false when no recent record exists (or the record is stale),
// in which case the caller falls back to the node-less Lookup / AverageAuthority
// / node global latency chain.
func (t *Table) LookupForNode(nodeID, egressIP, domain string, nowNs int64) (int, bool) {
	if nodeID == "" || domain == "" {
		return 0, false
	}
	key := nodeDomainKey{node: nodeKey{nodeID: nodeID, egressIP: egressIP}, domain: eTLDPlus1(domain)}

	t.mu.Lock()
	defer t.mu.Unlock()

	e, ok := t.byNode[key]
	if !ok {
		// The node's egress IP may have changed since the sample was written;
		// scan for any sample for this node+domain and keep the freshest one so
		// an IP rotation does not fragment (or lose) the node's history.
		for k, cand := range t.byNode {
			if k.node.nodeID == nodeID && k.domain == key.domain {
				if !ok || cand.lastNs > e.lastNs {
					e, ok = cand, true
				}
			}
		}
	}
	if !ok || isStaleLocked(e.lastNs, nowNs, t.decaySecs) {
		return 0, false
	}
	return int(math.Round(e.ewma)), true
}

// nodeLRUTouchLocked moves key to the tail of nodeLRU. Caller must hold t.mu.
func (t *Table) nodeLRUTouchLocked(key nodeDomainKey) {
	for i, k := range t.nodeLRU {
		if k == key {
			t.nodeLRU = append(t.nodeLRU[:i], t.nodeLRU[i+1:]...)
			t.nodeLRU = append(t.nodeLRU, key)
			return
		}
	}
}

// AverageAuthority returns the arithmetic mean of all authority domains'
// current ewma values. Returns 0 when no authority domain has been recorded.
func (t *Table) AverageAuthority() int {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.authority) == 0 {
		return 0
	}
	var sum float64
	for _, v := range t.authority {
		sum += float64(v)
	}
	return int(math.Round(sum / float64(len(t.authority))))
}

// AverageComparableAuthorities is the P2C third-level-fallback helper.
//
// Resin compares two nodes by the average of whichever authority domains
// either node has a record for; if neither node has any authority record, it
// falls back to [Table.AverageAuthority].
//
// This implementation returns [Table.AverageAuthority] directly. The a, b
// and nowNs parameters are retained on the signature so the integration phase
// (or a future revision) can plug in the finer-grained "average over the
// intersection of recorded authority domains" logic without changing call
// sites.
func (t *Table) AverageComparableAuthorities(a, b string, nowNs int64) int {
	_ = a
	_ = b
	_ = nowNs
	return t.AverageAuthority()
}

// decayWeight returns exp(-Δt/window), where Δt is (nowNs - lastNs) seconds.
// A non-positive Δt (clock skew or a same-tick re-record) yields weight 1.0,
// i.e. the old value is kept and blended with the new sample at the same
// instant; a first record (lastNs == 0) yields weight 0 so the new sample
// fully replaces the (absent) old value.
func decayWeight(lastNs, nowNs int64, decaySecs float64) float64 {
	if lastNs <= 0 {
		return 0
	}
	dt := float64(nowNs-lastNs) / 1e9
	if dt <= 0 {
		return 1
	}
	return math.Exp(-dt / decaySecs)
}

// isStaleLocked reports whether the sample at lastNs is stale relative to
// nowNs. A sample is stale when Δt exceeds staleFactor*decayWindow.
func isStaleLocked(lastNs, nowNs int64, decaySecs float64) bool {
	if lastNs <= 0 || nowNs < lastNs {
		return false
	}
	dt := float64(nowNs-lastNs) / 1e9
	return dt > staleFactor*decaySecs
}
