// Package sticky implements the sticky-lease state machine for per-account
// proxy affinity.
//
// Design notes (see docs/RESIN_BORROW_NOTES.md §2 items 1-3, 6):
//   - LeaseTable keeps a per-account Lease (value type, to avoid pointer-alias
//     races) keyed by account string in a sync.Map.
//   - The IP load counters (IPLoadStats) and the lease map are mutated together
//     inside a single sync.Mutex closure (the "Compute" closure from Resin's
//     xsync.Map.Compute, but implemented with stdlib). This guarantees the
//     lease state and the IP counters never diverge.
//   - decideStickyLease performs the three-branch decision (create / hit /
//     same-IP rotation) in one such mutex closure.
//   - The P2C selection algorithm is NOT implemented here; a P2CPicker is
//     injected by the caller (the routing package during integration). A
//     RandomPick fallback is provided for tests and default behavior.
//
// This package is deliberately decoupled from the rest of Astroxy: it imports
// only the standard library and defines its own Node / NodeView / LoadStats
// interfaces. The real implementations are supplied by the integration layer
// (entry/routing) via duck typing.
//
// Optional persistence: a LeaseTable constructed via NewLeaseTableWithStore
// can snapshot its leases to a LeaseStore (see lease_store.go) and reload them
// after a restart via Persist/Restore. The bbolt backend is in
// bolt_leasestore.go. NewLeaseTable (the original constructor) is unchanged
// and remains pure in-memory; its Persist/Restore are no-ops.
package sticky

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Lease is the sticky lease for one account. It is a value type: it is stored
// by value in the LeaseTable to avoid pointer-alias races between concurrent
// readers and the single writer (the mutex-guarded decision path).
//
// Account is populated only by Persist (it is stamped from the LeaseTable's
// map key before snapshotting) and consumed only by Restore (it becomes the
// map key when rebuilding the table). The in-memory decision path leaves
// Account empty — the authoritative account key lives in the LeaseTable's
// sync.Map, not on the Lease value. Persist/Restore are the only paths that
// read or write this field.
type Lease struct {
	ID             string `json:",omitempty"`
	Generation     uint64 `json:",omitempty"`
	RotationKey    string `json:",omitempty"`
	NodeID         string
	EgressIP       string
	CreatedAtNs    int64
	ExpiryNs       int64
	LastAccessedNs int64
	// Account is the LeaseTable map key for this lease. It is serialized by
	// Persist so a snapshot can round-trip through a LeaseStore and be rebuilt
	// by Restore without losing the account->lease association. In-memory
	// leases created by the decision path have Account="".
	Account string `json:",omitempty"`
}

// Node is a snapshot of a node as seen from the routing layer. Only the fields
// the sticky kernel cares about are present.
type Node struct {
	Reliability float64
	ID          string
	EgressIP    string
	LatencyMs   int
}

// NodeView provides a view of the currently routable live nodes. The
// implementation may take a lock; callers assume O(n) for LiveNodes.
type NodeView interface {
	// LiveNodes returns a snapshot of the live and enabled nodes.
	LiveNodes() []Node
	// NodeByID looks up a single node by ID. ok=false means it is not in the
	// view or not live.
	NodeByID(id string) (Node, bool)
}

// LoadStats provides the active-lease count per egress IP. This is the IP-load
// component used by P2C scoring in the routing layer.
type LoadStats interface {
	Count(egressIP string) int64
}

// DecideResult is the outcome of decideStickyLease.
type DecideResult struct {
	Lease   Lease // final lease (whether newly created or renewed)
	Created bool  // a brand-new lease was created
	Rotated bool  // a same-IP rotation happened (NodeID changed, EgressIP kept)
	Hit     bool  // an existing lease was renewed without changing nodes
}

// ErrNoLiveNodes is returned by decideStickyLease when the NodeView contains no
// routable nodes to assign.
var ErrNoLiveNodes = errors.New("sticky: no live nodes available")

// IPLoadStats counts active leases per egress IP using atomic counters. The
// zero value is NOT safe to use; always construct via NewIPLoadStats (or via
// NewLeaseTable which embeds one).
//
// Counters that drop to zero have their entry removed from the map to keep the
// map from growing without bound.
type IPLoadStats struct {
	mu   sync.Mutex
	vals map[string]*int64
}

// NewIPLoadStats returns an empty IPLoadStats.
func NewIPLoadStats() *IPLoadStats {
	return &IPLoadStats{vals: make(map[string]*int64)}
}

// Inc atomically increments the counter for ip by 1. An empty ip is a no-op
// (defensive: callers should never pass empty, but we never want to key on "").
func (s *IPLoadStats) Inc(ip string) {
	if ip == "" {
		return
	}
	s.mu.Lock()
	p, ok := s.vals[ip]
	if !ok {
		p = new(int64)
		s.vals[ip] = p
	}
	s.mu.Unlock()
	atomic.AddInt64(p, 1)
}

// Dec atomically decrements the counter for ip by 1. When the counter reaches
// zero the map entry is removed. An empty ip is a no-op. A Dec that would take
// the counter below zero clamps at zero (defensive: should not happen if
// create/delete are paired correctly).
func (s *IPLoadStats) Dec(ip string) {
	if ip == "" {
		return
	}
	s.mu.Lock()
	p, ok := s.vals[ip]
	if !ok {
		s.mu.Unlock()
		return
	}
	v := atomic.AddInt64(p, -1)
	if v <= 0 {
		// Clamp and clean up so the map does not grow without bound.
		if v < 0 {
			atomic.StoreInt64(p, 0)
		}
		delete(s.vals, ip)
	}
	s.mu.Unlock()
}

// Count returns the current counter for ip. Returns 0 for an unknown or empty
// ip.
func (s *IPLoadStats) Count(ip string) int64 {
	if ip == "" {
		return 0
	}
	s.mu.Lock()
	p, ok := s.vals[ip]
	s.mu.Unlock()
	if !ok {
		return 0
	}
	return atomic.LoadInt64(p)
}

// LeaseTable is the sticky-lease store. It combines a sync.Map (account ->
// Lease) with a sync.Mutex that guards joint updates to the map and the
// embedded IPLoadStats so the two never diverge.
//
// Readers (GetLease, AllLeases) go directly through the sync.Map and do not
// take the mutex; this is safe because Lease is a value type and the only
// writer path (CreateLease / DeleteLease / TouchLease / decideStickyLease)
// stores whole values under the mutex.
type LeaseTable struct {
	mu    sync.Mutex
	loads *IPLoadStats
	table sync.Map // account -> Lease

	// store is the optional persistence backend. When non-nil, Persist writes
	// a full lease snapshot to it and Restore reads one back. When nil,
	// Persist/Restore are no-ops that return nil (pure in-memory mode, the
	// default from NewLeaseTable). The field is immutable after construction
	// (set only by NewLeaseTableWithStore), so it is read without the mutex.
	store LeaseStore

	// dirty tracks account keys whose in-memory lease changed since the last
	// successful PersistDirty, so a flush can write only the changed subset
	// (O(D)) instead of a full snapshot (O(N)). Guarded by dirtyMu. The op
	// value is latest-wins: a key marked 'u' then 'd' ends as 'd', and vice
	// versa, so two rapid mutations on the same account flush as one write.
	dirtyMu sync.Mutex
	dirty   map[string]dirtyOp
}

// dirtyOp records the pending change for one account key: 'u' = upsert (the
// lease field carries the new value), 'd' = delete (the lease field is unused;
// the account is the dirty map key). It is a value type stored in the dirty map.
type dirtyOp struct {
	op    byte
	lease Lease
}

const (
	dirtyUpsert byte = 'u'
	dirtyDelete byte = 'd'
)

// markDirty records a pending change for account. It reads the current lease
// value from the table under the table mutex the caller already holds, so the
// staged lease matches what was just stored. latest-wins: a later mark on the
// same account overwrites the earlier op. The caller MUST hold t.mu.
func (t *LeaseTable) markDirty(account string, op byte) {
	if account == "" || t.store == nil {
		return
	}
	d := dirtyOp{op: op}
	if op == dirtyUpsert {
		if v, ok := t.table.Load(account); ok {
			d.lease = v.(Lease)
		}
	}
	t.dirtyMu.Lock()
	t.dirty[account] = d
	t.dirtyMu.Unlock()
}

// NewLeaseTable returns an empty LeaseTable with a fresh IPLoadStats and no
// persistence backend (pure in-memory). It is the original constructor and
// keeps its exact behavior: Persist/Restore on the returned table are no-ops.
func NewLeaseTable() *LeaseTable {
	return &LeaseTable{loads: NewIPLoadStats(), dirty: make(map[string]dirtyOp)}
}

// NewLeaseTableWithStore returns a LeaseTable whose Persist/Restore methods
// are backed by ls. If ls is nil, the table behaves exactly like one from
// NewLeaseTable (pure in-memory, Persist/Restore are no-ops). The store is
// immutable for the lifetime of the table; callers must not Close or reuse
// the underlying store while the table is alive.
//
// The table does NOT take a snapshot at construction; call Restore explicitly
// to load persisted leases back into the table. The integration layer decides
// when (e.g. once at startup, after the node view is ready).
func NewLeaseTableWithStore(ls LeaseStore) *LeaseTable {
	return &LeaseTable{loads: NewIPLoadStats(), store: ls, dirty: make(map[string]dirtyOp)}
}

// Stats returns the embedded IPLoadStats. Callers (e.g. the routing layer's
// P2C scorer) use it to read per-IP load. The returned value is shared; only
// the Count method is safe for concurrent use by arbitrary readers.
func (t *LeaseTable) Stats() LoadStats { return t.loads }

// CreateLease stores a lease for account, keeping the IP counters consistent.
// If account already had a lease, the old egress IP is decremented before the
// new one is incremented. The whole operation runs under the table mutex.
func (t *LeaseTable) CreateLease(account string, lease Lease) {
	if account == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.table.Load(account); ok {
		t.loads.Dec(old.(Lease).EgressIP)
	}
	t.loads.Inc(lease.EgressIP)
	if lease.ID == "" {
		lease.ID = uuid.NewString()
	}
	t.table.Store(account, lease)
	t.markDirty(account, dirtyUpsert)
}

// DeleteLease removes the lease for account and decrements its IP counter.
// No-op if no lease exists. Runs under the table mutex.
func (t *LeaseTable) DeleteLease(account string) {
	if account == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.table.Load(account); ok {
		t.loads.Dec(old.(Lease).EgressIP)
		t.table.Delete(account)
		t.markDirty(account, dirtyDelete)
	}
}

// TouchLease updates LastAccessedNs for account's lease. Returns false if no
// lease exists for account (and changes nothing). Runs under the table mutex.
func (t *LeaseTable) TouchLease(account string, nowNs int64) bool {
	if account == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.table.Load(account)
	if !ok {
		return false
	}
	l := v.(Lease)
	l.LastAccessedNs = nowNs
	t.table.Store(account, l)
	t.markDirty(account, dirtyUpsert)
	return true
}

// GetLease returns the current lease for account, or ok=false if none.
func (t *LeaseTable) GetLease(account string) (Lease, bool) {
	v, ok := t.table.Load(account)
	if !ok {
		return Lease{}, false
	}
	return v.(Lease), true
}

// AllLeases returns a snapshot of all leases. The order is unspecified (sync.Map
// Range order is non-deterministic). Used by the cleaner and tests.
func (t *LeaseTable) AllLeases() []Lease {
	out := make([]Lease, 0)
	t.table.Range(func(key, v any) bool {
		lease := v.(Lease)
		lease.Account = key.(string)
		out = append(out, lease)
		return true
	})
	return out
}

func (t *LeaseTable) ActiveCount(prefix string, nowNs int64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	count := 0
	t.table.Range(func(key, value any) bool {
		account := key.(string)
		if !strings.HasPrefix(account, prefix) {
			return true
		}
		lease := value.(Lease)
		if lease.ExpiryNs > nowNs {
			count++
		} else {
			t.loads.Dec(lease.EgressIP)
			t.table.Delete(account)
			t.markDirty(account, dirtyDelete)
		}
		return true
	})
	return count
}

// allLeasesWithAccounts returns a snapshot of all leases alongside their
// account keys. The order is unspecified. It is the Persist path's source of
// truth: the account key lives in the sync.Map, not on the Lease value, so it
// must be captured here and stamped onto Lease.Account before serialization.
func (t *LeaseTable) allLeasesWithAccounts() []Lease {
	out := make([]Lease, 0)
	t.table.Range(func(k, v any) bool {
		l := v.(Lease)
		l.Account = k.(string)
		out = append(out, l)
		return true
	})
	return out
}

// Persist writes a full snapshot of the current lease table to the configured
// LeaseStore. It is a best-effort, full-snapshot replace (SaveLeases): the
// store is cleared and repopulated with exactly the live leases. Calling
// Persist on a table with no store (NewLeaseTable) is a no-op that returns
// nil, so the in-memory default remains a zero-cost path.
//
// Persist is safe for concurrent use with the decision path. It snapshots
// the sync.Map via allLeasesWithAccounts (which uses Range, lock-free like
// AllLeases) and then calls SaveLeases outside any lock. A concurrent
// CreateLease/decideStickyLease therefore races Persist only at the snapshot
// boundary — the snapshot is a consistent point-in-time view, and the next
// Persist picks up any changes that landed after it. Persist never blocks
// the decision path on I/O.
//
// Persistence is a weak cache: a Persist failure is surfaced to the caller
// but never corrupts the in-memory table. The integration layer may retry on
// transient errors.
func (t *LeaseTable) Persist(ctx context.Context) error {
	if t.store == nil {
		return nil
	}
	snapshot := t.allLeasesWithAccounts()
	if err := t.store.SaveLeases(ctx, snapshot); err != nil {
		return err
	}
	// A successful full Persist makes the on-disk state an exact mirror of the
	// in-memory table, so there are no pending dirty changes left to flush.
	t.dirtyMu.Lock()
	t.dirty = make(map[string]dirtyOp)
	t.dirtyMu.Unlock()
	return nil
}

// PersistDirty flushes only the leases changed since the last successful
// PersistDirty/Persist (O(D) in the number of changed accounts) instead of
// rewriting the whole table (O(N)). It is the incremental complement to
// Persist: the caller stamps each staged upsert lease with its account key
// (which lives in the dirty map key, not on the lease value) and hands the
// upserts + deletes to SaveDirtyLeases in one transaction.
//
// On a successful flush the dirty set is cleared. On failure it is preserved
// so the next PersistDirty retries the same changes (a partial on-disk state
// is impossible: SaveDirtyLeases is one transaction, so it either commits the
// whole change set or rolls back, and the dirty set still reflects what was
// staged). latest-wins deduplication means a key mutated several times between
// flushes stages as a single op.
//
// Calling PersistDirty on a table with no store (NewLeaseTable) is a no-op that
// returns nil. Calling it when nothing is dirty is also a no-op. PersistDirty
// never blocks the decision path on I/O: it snapshots the dirty set under
// dirtyMu and calls SaveDirtyLeases outside any lock.
func (t *LeaseTable) PersistDirty(ctx context.Context) error {
	if t.store == nil {
		return nil
	}
	t.dirtyMu.Lock()
	if len(t.dirty) == 0 {
		t.dirtyMu.Unlock()
		return nil
	}
	dirty := t.dirty
	t.dirty = make(map[string]dirtyOp)
	t.dirtyMu.Unlock()

	upserts := make([]Lease, 0, len(dirty))
	deletes := make([]string, 0, len(dirty))
	for acct, d := range dirty {
		switch d.op {
		case dirtyUpsert:
			l := d.lease
			l.Account = acct
			upserts = append(upserts, l)
		case dirtyDelete:
			deletes = append(deletes, acct)
		}
	}
	if err := t.store.SaveDirtyLeases(ctx, upserts, deletes); err != nil {
		// Replay the staged changes back into the dirty set so the next flush
		// retries them. A concurrent mutation may have staged a newer op for
		// the same key in the meantime; keep that newer one (it supersedes).
		t.dirtyMu.Lock()
		for acct, d := range dirty {
			if _, ok := t.dirty[acct]; !ok {
				t.dirty[acct] = d
			}
		}
		t.dirtyMu.Unlock()
		return err
	}
	return nil
}

// Restore loads the persisted lease snapshot from the configured LeaseStore
// and rebuilds the in-memory table. Expired leases (ExpiryNs <= now, where
// now is time.Now().UnixNano()) are dropped and not rebuilt — they are stale
// state and re-selecting a fresh node on the next request is the correct
// behavior. The IP counters (IPLoadStats) are rebuilt from the restored
// leases so Count matches the set of live leases exactly (the same invariant
// createLeaseLocked maintains).
//
// Restore runs the entire rebuild under the table mutex: it clears the
// sync.Map and the IPLoadStats, then for each unexpired persisted lease it
// stores the lease (stamping its Account back as the map key) and Increments
// the EgressIP counter. The mutex makes the clear+rebuild atomic with respect
// to the decision path — a concurrent DecideStickyLease sees either the old
// table or the fully restored table, never a half-rebuilt one.
//
// Calling Restore on a table with no store (NewLeaseTable) is a no-op that
// returns nil. Calling Restore on a non-empty table clears it first, so
// Restore is idempotent and safe to call repeatedly (e.g. on retry).
func (t *LeaseTable) Restore(ctx context.Context) error {
	if t.store == nil {
		return nil
	}
	loaded, err := t.store.LoadLeases(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UnixNano()
	t.mu.Lock()
	defer t.mu.Unlock()
	// Clear the existing map and counters so Restore is a clean rebuild, not
	// an additive merge. A stale entry from a prior in-memory state would
	// otherwise double-count its IP or resurrect an account that was deleted.
	t.table.Range(func(k, _ any) bool {
		t.table.Delete(k)
		return true
	})
	t.loads = NewIPLoadStats()
	// Restore rebuilds the table from the authoritative on-disk snapshot, so
	// there are no pending dirty changes to carry over: any pre-Restore dirty
	// set referred to leases that are about to be replaced wholesale.
	t.dirtyMu.Lock()
	t.dirty = make(map[string]dirtyOp)
	t.dirtyMu.Unlock()
	for _, l := range loaded {
		// Drop expired leases. ExpiryNs is a UnixNano deadline; a lease with
		// ExpiryNs == 0 (unset) is treated as expired so a corrupt snapshot
		// cannot pin a counter forever.
		if l.ExpiryNs <= now {
			continue
		}
		account := l.Account
		if account == "" {
			// No account key -> cannot rebuild the map entry. Skip rather
			// than synthesize a key; a counter for an anonymous lease would
			// never be reachable by DecideStickyLease and never decremented.
			continue
		}
		// Stamp the account key back onto the in-memory lease and store it.
		// The Account field is not used by the decision path, but keeping it
		// set makes a subsequent Persist a no-op snapshot transformation.
		l.Account = account
		if l.ID == "" {
			l.ID = uuid.NewString()
		}
		t.loads.Inc(l.EgressIP)
		t.table.Store(account, l)
	}
	return nil
}

// decideStickyLease performs the three-branch sticky decision under one
// mutex closure:
//  1. No existing lease -> createLease: pick a live node via pick, create a
//     lease with ExpiryNs = nowNs + ttlNs, Inc the new IP counter.
//  2. Existing lease, not expired -> tryLeaseHit: if the node is still live
//     and its EgressIP matches the lease, just Touch LastAccessedNs (Hit=true).
//     If the node is dead or its EgressIP changed, fall through to branch 3.
//  3. Existing lease, expired (or demoted from branch 2) ->
//     tryLeaseSameIPRotation: among LiveNodes with the same EgressIP as the
//     expired lease, pick one via pick and replace the NodeID while keeping
//     the EgressIP. The IP counter is NOT touched (EgressIP unchanged). If no
//     same-IP node is available, fall back to createLease (any live node):
//     Dec the old IP and Inc the new IP.
//
// targetDomain is preserved in the signature for the integration stage (the
// injected P2CPicker may use it for per-domain latency scoring). The sticky
// kernel itself and RandomPick ignore it.
//
// Invariants:
//   - IP counters always agree with the set of live leases' EgressIPs.
//   - Same-IP rotation never touches the IP counter (EgressIP unchanged).
//   - Create decrements the old IP (if any) and increments the new IP under the
//     same lock.
func (t *LeaseTable) decideStickyLease(view NodeView, account string, targetDomain string, nowNs int64, ttlNs int64, pick P2CPicker) (DecideResult, error) {
	if account == "" {
		return DecideResult{}, errors.New("sticky: empty account")
	}
	_ = targetDomain // preserved for injected P2C; ignored by this package

	t.mu.Lock()
	defer t.mu.Unlock()

	v, loaded := t.table.Load(account)
	existing := Lease{}
	if loaded {
		existing = v.(Lease)
	}

	// Branch 2: existing and not expired.
	if loaded && existing.ExpiryNs > nowNs {
		node, ok := view.NodeByID(existing.NodeID)
		if ok && node.EgressIP == existing.EgressIP {
			// Hit: node still live and IP unchanged. Just touch.
			existing.LastAccessedNs = nowNs
			t.table.Store(account, existing)
			t.markDirty(account, dirtyUpsert)
			return DecideResult{Lease: existing, Hit: true}, nil
		}
		// Demote: node dead or IP changed -> same-IP rotation (branch 3).
		return t.tryLeaseSameIPRotationLocked(view, account, existing, nowNs, ttlNs, pick)
	}

	// Branch 3: existing but expired.
	if loaded {
		return t.tryLeaseSameIPRotationLocked(view, account, existing, nowNs, ttlNs, pick)
	}

	// Branch 1: no existing lease -> create.
	return t.createLeaseLocked(view, account, "", nowNs, ttlNs, pick)
}

// createLeaseLocked creates a new lease. oldIP, if non-empty, is the egress IP
// of a prior lease being replaced (its counter is decremented). The caller
// MUST hold t.mu.
func (t *LeaseTable) createLeaseLocked(view NodeView, account, oldIP string, nowNs int64, ttlNs int64, pick P2CPicker) (DecideResult, error) {
	nodes := view.LiveNodes()
	if len(nodes) == 0 {
		return DecideResult{}, ErrNoLiveNodes
	}
	node, ok := pick(nodes)
	if !ok {
		return DecideResult{}, ErrNoLiveNodes
	}
	lease := Lease{
		ID:             uuid.NewString(),
		NodeID:         node.ID,
		EgressIP:       node.EgressIP,
		CreatedAtNs:    nowNs,
		ExpiryNs:       nowNs + ttlNs,
		LastAccessedNs: nowNs,
	}
	if oldIP != "" {
		t.loads.Dec(oldIP)
	}
	t.loads.Inc(lease.EgressIP)
	if lease.ID == "" {
		lease.ID = uuid.NewString()
	}
	t.table.Store(account, lease)
	t.markDirty(account, dirtyUpsert)
	return DecideResult{Lease: lease, Created: true}, nil
}

// tryLeaseSameIPRotationLocked attempts to find another live node with the
// same EgressIP as the existing (expired or demoted) lease. If found, it
// replaces the NodeID while keeping the EgressIP; the IP counter is NOT
// changed. If none found, it falls back to createLeaseLocked (any live node),
// which decrements the old IP and increments the new IP.
//
// The caller MUST hold t.mu.
func (t *LeaseTable) tryLeaseSameIPRotationLocked(view NodeView, account string, existing Lease, nowNs int64, ttlNs int64, pick P2CPicker) (DecideResult, error) {
	if existing.EgressIP != "" {
		sameIP := make([]Node, 0)
		for _, n := range view.LiveNodes() {
			if n.EgressIP == existing.EgressIP {
				sameIP = append(sameIP, n)
			}
		}
		if len(sameIP) > 0 {
			node, ok := pick(sameIP)
			if ok {
				lease := Lease{
					ID: existing.ID, Generation: existing.Generation + 1,
					NodeID:         node.ID,
					EgressIP:       existing.EgressIP, // kept
					CreatedAtNs:    nowNs,
					ExpiryNs:       nowNs + ttlNs,
					LastAccessedNs: nowNs,
				}
				if lease.ID == "" || existing.ExpiryNs <= nowNs {
					lease.ID = uuid.NewString()
				}
				// IP counter unchanged: EgressIP did not change.
				t.table.Store(account, lease)
				t.markDirty(account, dirtyUpsert)
				return DecideResult{Lease: lease, Rotated: true}, nil
			}
		}
	}
	// No same-IP candidate -> create a fresh lease on any live node. The old
	// IP counter is decremented and the new one incremented inside.
	return t.createLeaseLocked(view, account, existing.EgressIP, nowNs, ttlNs, pick)
}

// DecideStickyLease is the exported wrapper around decideStickyLease so the
// integration layer (entry / routing) can call it without reaching into the
// unexported method. It preserves the same semantics.
func (t *LeaseTable) DecideStickyLease(view NodeView, account string, targetDomain string, nowNs int64, ttlNs int64, pick P2CPicker) (DecideResult, error) {
	return t.decideStickyLease(view, account, targetDomain, nowNs, ttlNs, pick)
}
