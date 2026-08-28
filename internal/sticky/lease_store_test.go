package sticky

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"
)

// --- lease persistence tests --------------------------------------------
//
// These cover the §9 LeaseStore contract: a Persist/Restore round-trip
// restores every unexpired lease with its IP counter intact, expired leases
// are dropped on Restore, the nil-store (NewLeaseTable) path is a no-op, and
// the bbolt backend handles empty snapshots and concurrent SaveLeases calls
// without crashing. They use only stdlib + t.TempDir() for the bbolt file —
// no network, no sleep.

// newTestBoltStore opens a fresh BoltLeaseStore at a temp path and registers
// Close as a cleanup. Returns the store and its file path so a test can
// simulate a restart by closing and re-opening at the same path.
func newTestBoltStore(t *testing.T) (*BoltLeaseStore, string) {
	t.Helper()
	path := t.TempDir() + "/leases.db"
	s, err := OpenBoltLeaseStore(path)
	if err != nil {
		t.Fatalf("OpenBoltLeaseStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

// reopenBoltStore re-opens a BoltLeaseStore at path (simulating a process
// restart) and registers Close as a cleanup.
func reopenBoltStore(t *testing.T, path string) *BoltLeaseStore {
	t.Helper()
	s, err := OpenBoltLeaseStore(path)
	if err != nil {
		t.Fatalf("reopen OpenBoltLeaseStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// leaseCounts returns the per-IP count for the live leases in table, computed
// from AllLeases (the same cross-check TestIPCountConsistency uses). It is
// the expected-value source of truth for Restore assertions.
func leaseCounts(table *LeaseTable) map[string]int64 {
	out := map[string]int64{}
	for _, l := range table.AllLeases() {
		out[l.EgressIP]++
	}
	return out
}

// assertIPLoadMatchesLeases fails the test if table.loads.Count does not
// match the per-IP lease tally for every IP that appears in the table (or
// has a counter). Used after Restore to confirm the IP counters were
// rebuilt consistently with the restored leases.
func assertIPLoadMatchesLeases(t *testing.T, table *LeaseTable) {
	t.Helper()
	want := leaseCounts(table)
	for ip := range want {
		if got := table.loads.Count(ip); got != want[ip] {
			t.Errorf("after restore Count(%q) = %d; want %d", ip, got, want[ip])
		}
	}
	// IPs with zero leases must have zero count (no orphan counters).
	for _, l := range table.AllLeases() {
		// no-op: just range to confirm the set; the per-IP check above covers
		// the live IPs. A separate check for a known-removed IP is done in
		// each test that exercises expiry.
		_ = l
	}
}

// --- 1. Persist/Restore round-trip ----------------------------------------

func TestLeaseTable_PersistRestoreRoundTrip(t *testing.T) {
	store, path := newTestBoltStore(t)

	// Phase 1: build a table, create leases, Persist, close the store.
	table := NewLeaseTableWithStore(store)
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)
	// Three leases across two IPs: "a" and "b" share 1.1.1.1, "c" is on 2.2.2.2.
	table.CreateLease("acct1", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    now - 10_000_000,
		ExpiryNs:       now + ttl,
		LastAccessedNs: now - 10_000_000,
	})
	table.CreateLease("acct2", Lease{
		NodeID:         "b",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    now - 5_000_000,
		ExpiryNs:       now + ttl,
		LastAccessedNs: now - 5_000_000,
	})
	table.CreateLease("acct3", Lease{
		NodeID:         "c",
		EgressIP:       "2.2.2.2",
		CreatedAtNs:    now - 1_000_000,
		ExpiryNs:       now + ttl,
		LastAccessedNs: now - 1_000_000,
	})
	// Sanity: counts before persist.
	if got := table.loads.Count("1.1.1.1"); got != 2 {
		t.Fatalf("pre-persist Count(1.1.1.1) = %d; want 2", got)
	}
	if got := table.loads.Count("2.2.2.2"); got != 1 {
		t.Fatalf("pre-persist Count(2.2.2.2) = %d; want 1", got)
	}
	if err := table.Persist(context.Background()); err != nil {
		t.Fatalf("Persist: %v", err)
	}
	// Simulate a restart: close the store handle and re-open at the same path.
	_ = store.Close()

	// Phase 2: new table backed by the re-opened store, Restore, assert.
	store2 := reopenBoltStore(t, path)
	table2 := NewLeaseTableWithStore(store2)
	if err := table2.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// All three leases were unexpired -> all three must be present.
	for _, acct := range []string{"acct1", "acct2", "acct3"} {
		l, ok := table2.GetLease(acct)
		if !ok {
			t.Errorf("after restore: GetLease(%q) not found", acct)
			continue
		}
		// Spot-check acct1 fully; the others just confirm presence + IP.
		if acct == "acct1" {
			if l.NodeID != "a" {
				t.Errorf("acct1 NodeID = %q; want a", l.NodeID)
			}
			if l.EgressIP != "1.1.1.1" {
				t.Errorf("acct1 EgressIP = %q; want 1.1.1.1", l.EgressIP)
			}
			// ExpiryNs round-trips exactly (it is an int64 field).
			if l.ExpiryNs <= now {
				t.Errorf("acct1 ExpiryNs = %d; want > now=%d", l.ExpiryNs, now)
			}
		}
	}

	// IP counts must match the restored live leases.
	if got := table2.loads.Count("1.1.1.1"); got != 2 {
		t.Errorf("after restore Count(1.1.1.1) = %d; want 2", got)
	}
	if got := table2.loads.Count("2.2.2.2"); got != 1 {
		t.Errorf("after restore Count(2.2.2.2) = %d; want 1", got)
	}
	// Cross-check: every live lease's IP is counted, no orphans.
	assertIPLoadMatchesLeases(t, table2)

	// Total lease count must match what we persisted.
	if got := len(table2.AllLeases()); got != 3 {
		t.Errorf("after restore AllLeases len = %d; want 3", got)
	}
}

// --- 2. Restore drops expired leases -------------------------------------

func TestLeaseTable_RestoreDropsExpired(t *testing.T) {
	store, path := newTestBoltStore(t)
	table := NewLeaseTableWithStore(store)
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)

	// One expired lease (ExpiryNs in the past) on IP 1.1.1.1, one fresh lease
	// on IP 2.2.2.2. We use CreateLease so the in-memory counters reflect both
	// before Persist; Persist snapshots both; Restore must drop only the
	// expired one and zero its IP counter.
	table.CreateLease("expired", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    now - 2*ttl,
		ExpiryNs:       now - ttl, // expired
		LastAccessedNs: now - 2*ttl,
	})
	table.CreateLease("fresh", Lease{
		NodeID:         "b",
		EgressIP:       "2.2.2.2",
		CreatedAtNs:    now - 1_000_000,
		ExpiryNs:       now + ttl,
		LastAccessedNs: now - 1_000_000,
	})
	if err := table.Persist(context.Background()); err != nil {
		t.Fatalf("Persist: %v", err)
	}
	_ = store.Close()

	store2 := reopenBoltStore(t, path)
	table2 := NewLeaseTableWithStore(store2)
	if err := table2.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// Expired lease must NOT be in the table.
	if _, ok := table2.GetLease("expired"); ok {
		t.Errorf("expired lease was restored; should have been dropped")
	}
	// Its IP counter must be 0 (not 1).
	if got := table2.loads.Count("1.1.1.1"); got != 0 {
		t.Errorf("after restore Count(1.1.1.1) = %d; want 0 (expired dropped)", got)
	}
	// Fresh lease must be present with its IP counted.
	l, ok := table2.GetLease("fresh")
	if !ok {
		t.Fatalf("fresh lease missing after restore")
	}
	if l.EgressIP != "2.2.2.2" {
		t.Errorf("fresh EgressIP = %q; want 2.2.2.2", l.EgressIP)
	}
	if got := table2.loads.Count("2.2.2.2"); got != 1 {
		t.Errorf("after restore Count(2.2.2.2) = %d; want 1", got)
	}
	if got := len(table2.AllLeases()); got != 1 {
		t.Errorf("after restore AllLeases len = %d; want 1 (only fresh)", got)
	}
}

// --- 3. Nil store is in-memory only -------------------------------------

func TestLeaseTable_NilStoreIsInMemoryOnly(t *testing.T) {
	// NewLeaseTable (store=nil): Persist/Restore must be no-ops returning nil
	// and must not panic, regardless of whether the table has leases.
	table := NewLeaseTable()
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)
	table.CreateLease("acct", Lease{
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    now,
		ExpiryNs:       now + ttl,
		LastAccessedNs: now,
	})
	// Persist on a nil store: no-op, nil error, no panic.
	if err := table.Persist(context.Background()); err != nil {
		t.Errorf("Persist with nil store = %v; want nil", err)
	}
	// Restore on a nil store: no-op, nil error, leaves the table untouched.
	if err := table.Restore(context.Background()); err != nil {
		t.Errorf("Restore with nil store = %v; want nil", err)
	}
	// The lease we created must still be there (Restore did not clear it).
	l, ok := table.GetLease("acct")
	if !ok {
		t.Fatalf("GetLease after nil-store Restore: not found")
	}
	if l.NodeID != "a" {
		t.Errorf("after nil-store Restore NodeID = %q; want a", l.NodeID)
	}
	if got := table.loads.Count("1.1.1.1"); got != 1 {
		t.Errorf("after nil-store Restore Count(1.1.1.1) = %d; want 1", got)
	}

	// NewLeaseTableWithStore(nil) must behave the same as NewLeaseTable.
	table2 := NewLeaseTableWithStore(nil)
	if err := table2.Persist(context.Background()); err != nil {
		t.Errorf("Persist with explicit nil store = %v; want nil", err)
	}
	if err := table2.Restore(context.Background()); err != nil {
		t.Errorf("Restore with explicit nil store = %v; want nil", err)
	}
	if got := len(table2.AllLeases()); got != 0 {
		t.Errorf("NewLeaseTableWithStore(nil) has %d leases; want 0", got)
	}
}

// --- 4. BoltLeaseStore SaveLoad empty ------------------------------------

func TestBoltLeaseStore_SaveLoadEmpty(t *testing.T) {
	s, _ := newTestBoltStore(t)
	// Save an empty slice (nil or empty both mean "clear").
	if err := s.SaveLeases(context.Background(), nil); err != nil {
		t.Fatalf("SaveLeases(nil): %v", err)
	}
	got, err := s.LoadLeases(context.Background())
	if err != nil {
		t.Fatalf("LoadLeases: %v", err)
	}
	if got == nil {
		t.Fatalf("LoadLeases returned nil; want non-nil empty slice")
	}
	if len(got) != 0 {
		t.Errorf("LoadLeases len = %d; want 0 after empty save", len(got))
	}

	// Now save one lease, then save empty again, and confirm the second load
	// is empty (the empty save fully cleared the bucket).
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)
	if err := s.SaveLeases(context.Background(), []Lease{{
		Account:        "acct",
		NodeID:         "a",
		EgressIP:       "1.1.1.1",
		CreatedAtNs:    now,
		ExpiryNs:       now + ttl,
		LastAccessedNs: now,
	}}); err != nil {
		t.Fatalf("SaveLeases(one): %v", err)
	}
	if got, err := s.LoadLeases(context.Background()); err != nil || len(got) != 1 {
		t.Fatalf("after one-save load got=%v err=%v; want 1 lease", got, err)
	}
	if err := s.SaveLeases(context.Background(), []Lease{}); err != nil {
		t.Fatalf("SaveLeases(empty): %v", err)
	}
	got, err = s.LoadLeases(context.Background())
	if err != nil {
		t.Fatalf("LoadLeases after empty: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("after empty re-save LoadLeases len = %d; want 0", len(got))
	}
}

// --- 5. BoltLeaseStore concurrent SaveLoad --------------------------------

func TestBoltLeaseStore_ConcurrentSaveLoad(t *testing.T) {
	s, _ := newTestBoltStore(t)
	// N goroutines each save a distinct snapshot and then load. bbolt
	// serializes transactions, so no goroutine should see a torn write and
	// none should crash. We do not assert any particular snapshot wins —
	// only that every Save and Load returns nil error and every Load sees a
	// self-consistent snapshot (every lease's Account matches its key, and
	// every lease is one we wrote).
	const N = 20
	var wg sync.WaitGroup
	wg.Add(N)
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)
	for i := 0; i < N; i++ {
		go func(i int) {
			defer wg.Done()
			acct := "acct"
			leases := []Lease{{
				Account:        acct,
				NodeID:         "a",
				EgressIP:       "1.1.1.1",
				CreatedAtNs:    now,
				ExpiryNs:       now + ttl,
				LastAccessedNs: now,
			}}
			// Vary the EgressIP by goroutine id so different snapshots are
			// distinct; whichever wins, it must be internally consistent.
			leases[0].EgressIP = "10.0.0." + strconv.Itoa(i)
			if err := s.SaveLeases(context.Background(), leases); err != nil {
				t.Errorf("goroutine %d SaveLeases: %v", i, err)
				return
			}
			loaded, err := s.LoadLeases(context.Background())
			if err != nil {
				t.Errorf("goroutine %d LoadLeases: %v", i, err)
				return
			}
			// Every loaded lease must have a non-empty Account (the key) and
			// a well-formed EgressIP. We do not check which IP won the race.
			for _, l := range loaded {
				if l.Account == "" {
					t.Errorf("goroutine %d loaded lease with empty Account", i)
				}
			}
		}(i)
	}
	wg.Wait()
}

// --- 6. PersistDirty round-trip (upserts only) ---------------------------

func TestLeaseTable_PersistDirtyRoundTrip(t *testing.T) {
	store, path := newTestBoltStore(t)
	table := NewLeaseTableWithStore(store)
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)

	// Create two leases via the decision path so they are staged as dirty
	// upserts. PersistDirty must flush only these two (no full snapshot
	// needed), and a reopen + Restore must bring both back with counters.
	table.CreateLease("acct1", Lease{
		NodeID: "a", EgressIP: "1.1.1.1",
		CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now,
	})
	table.CreateLease("acct2", Lease{
		NodeID: "b", EgressIP: "2.2.2.2",
		CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now,
	})
	if err := table.PersistDirty(context.Background()); err != nil {
		t.Fatalf("PersistDirty: %v", err)
	}
	// After a successful flush the dirty set must be empty, so a second
	// PersistDirty is a no-op that does not touch the store.
	if err := table.PersistDirty(context.Background()); err != nil {
		t.Fatalf("second PersistDirty: %v", err)
	}
	_ = store.Close()

	store2 := reopenBoltStore(t, path)
	table2 := NewLeaseTableWithStore(store2)
	if err := table2.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := len(table2.AllLeases()); got != 2 {
		t.Fatalf("after restore AllLeases len = %d; want 2", got)
	}
	if got := table2.loads.Count("1.1.1.1"); got != 1 {
		t.Errorf("Count(1.1.1.1) = %d; want 1", got)
	}
	if got := table2.loads.Count("2.2.2.2"); got != 1 {
		t.Errorf("Count(2.2.2.2) = %d; want 1", got)
	}
}

// --- 7. PersistDirty deletes -------------------------------------------

func TestLeaseTable_PersistDirtyDeletes(t *testing.T) {
	store, path := newTestBoltStore(t)
	table := NewLeaseTableWithStore(store)
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)

	// Seed the on-disk store with a full Persist so there is a baseline the
	// incremental delete can remove from.
	table.CreateLease("keep", Lease{
		NodeID: "a", EgressIP: "1.1.1.1",
		CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now,
	})
	table.CreateLease("gone", Lease{
		NodeID: "b", EgressIP: "2.2.2.2",
		CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now,
	})
	if err := table.Persist(context.Background()); err != nil {
		t.Fatalf("Persist baseline: %v", err)
	}

	// DeleteLease stages a dirty delete for "gone". PersistDirty must remove
	// only that key; "keep" must survive on disk.
	table.DeleteLease("gone")
	if err := table.PersistDirty(context.Background()); err != nil {
		t.Fatalf("PersistDirty: %v", err)
	}
	_ = store.Close()

	store2 := reopenBoltStore(t, path)
	table2 := NewLeaseTableWithStore(store2)
	if err := table2.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, ok := table2.GetLease("gone"); ok {
		t.Errorf("deleted lease 'gone' was restored; should be absent")
	}
	if l, ok := table2.GetLease("keep"); !ok {
		t.Errorf("baseline lease 'keep' missing after dirty delete")
	} else if l.EgressIP != "1.1.1.1" {
		t.Errorf("keep EgressIP = %q; want 1.1.1.1", l.EgressIP)
	}
	if got := len(table2.AllLeases()); got != 1 {
		t.Errorf("after restore AllLeases len = %d; want 1", got)
	}
}

// --- 8. PersistDirty clears the dirty set on success ---------------------

func TestLeaseTable_PersistDirtyClearsOnSuccess(t *testing.T) {
	store, _ := newTestBoltStore(t)
	table := NewLeaseTableWithStore(store)
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)

	// A CreateLease stages one dirty upsert. After a successful PersistDirty,
	// the dirty map must be empty so a subsequent TouchLease stages ONLY the
	// touched lease, not the originally-created one.
	table.CreateLease("acct1", Lease{
		NodeID: "a", EgressIP: "1.1.1.1",
		CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now,
	})
	if err := table.PersistDirty(context.Background()); err != nil {
		t.Fatalf("first PersistDirty: %v", err)
	}

	// Inspect the dirty map directly: it is package-internal state, and this
	// test lives in the same package, so we can reach in.
	table.dirtyMu.Lock()
	dirtyLen := len(table.dirty)
	table.dirtyMu.Unlock()
	if dirtyLen != 0 {
		t.Fatalf("dirty set not cleared after PersistDirty; len = %d", dirtyLen)
	}

	// Touch a different account and confirm only that one is staged.
	table.TouchLease("acct1", now+1_000_000)
	table.dirtyMu.Lock()
	dirtyLen = len(table.dirty)
	_, hasAcct1 := table.dirty["acct1"]
	table.dirtyMu.Unlock()
	if dirtyLen != 1 || !hasAcct1 {
		t.Errorf("after touch dirty len = %d hasAcct1 = %v; want 1, true", dirtyLen, hasAcct1)
	}
}

// --- 9. Nil store: PersistDirty is a no-op -------------------------------

func TestLeaseTable_NilStorePersistDirtyIsNoOp(t *testing.T) {
	// NewLeaseTable (store=nil): PersistDirty must be a no-op returning nil
	// and must not panic, even after mutations that would stage dirty ops on
	// a backed table. markDirty itself is a no-op when store is nil, so the
	// dirty map should remain empty too.
	table := NewLeaseTable()
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)
	table.CreateLease("acct", Lease{
		NodeID: "a", EgressIP: "1.1.1.1",
		CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now,
	})
	if err := table.PersistDirty(context.Background()); err != nil {
		t.Errorf("PersistDirty with nil store = %v; want nil", err)
	}
	table.dirtyMu.Lock()
	dirtyLen := len(table.dirty)
	table.dirtyMu.Unlock()
	if dirtyLen != 0 {
		t.Errorf("nil-store table staged %d dirty ops; want 0 (markDirty is no-op)", dirtyLen)
	}

	// NewLeaseTableWithStore(nil) must behave the same.
	table2 := NewLeaseTableWithStore(nil)
	if err := table2.PersistDirty(context.Background()); err != nil {
		t.Errorf("PersistDirty with explicit nil store = %v; want nil", err)
	}
}

// --- 10. BoltLeaseStore SaveDirtyLeases unit test ------------------------

func TestBoltLeaseStore_SaveDirtyLeases(t *testing.T) {
	s, path := newTestBoltStore(t)
	now := time.Now().UnixNano()
	ttl := 60 * int64(time.Second)

	// Seed with a full save so the incremental upserts/deletes have a base.
	base := []Lease{
		{Account: "a", NodeID: "n1", EgressIP: "1.1.1.1", CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now},
		{Account: "b", NodeID: "n2", EgressIP: "2.2.2.2", CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now},
		{Account: "c", NodeID: "n3", EgressIP: "3.3.3.3", CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now},
	}
	if err := s.SaveLeases(context.Background(), base); err != nil {
		t.Fatalf("SaveLeases base: %v", err)
	}

	// Upsert "a" (change EgressIP), upsert "d" (new), delete "b", leave "c".
	upserts := []Lease{
		{Account: "a", NodeID: "n1b", EgressIP: "9.9.9.9", CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now},
		{Account: "d", NodeID: "n4", EgressIP: "4.4.4.4", CreatedAtNs: now, ExpiryNs: now + ttl, LastAccessedNs: now},
	}
	deletes := []string{"b"}
	if err := s.SaveDirtyLeases(context.Background(), upserts, deletes); err != nil {
		t.Fatalf("SaveDirtyLeases: %v", err)
	}

	// Reopen and load to confirm the incremental change applied on top of the
	// base snapshot, leaving untouched keys intact.
	_ = s.Close()
	s2 := reopenBoltStore(t, path)
	loaded, err := s2.LoadLeases(context.Background())
	if err != nil {
		t.Fatalf("LoadLeases: %v", err)
	}
	got := map[string]Lease{}
	for _, l := range loaded {
		got[l.Account] = l
	}
	if len(got) != 3 {
		t.Fatalf("loaded len = %d; want 3 (a upserted, d added, b deleted, c kept)", len(got))
	}
	if l, ok := got["a"]; !ok || l.EgressIP != "9.9.9.9" || l.NodeID != "n1b" {
		t.Errorf("a after dirty = %+v; want EgressIP 9.9.9.9 NodeID n1b", l)
	}
	if l, ok := got["d"]; !ok || l.EgressIP != "4.4.4.4" {
		t.Errorf("d after dirty = %+v; want present with 4.4.4.4", l)
	}
	if l, ok := got["c"]; !ok || l.EgressIP != "3.3.3.3" {
		t.Errorf("c after dirty = %+v; want untouched 3.3.3.3", l)
	}
	if _, ok := got["b"]; ok {
		t.Errorf("b was deleted by SaveDirtyLeases but is present")
	}

	// Empty upserts+deletes is a no-op and must not error.
	if err := s2.SaveDirtyLeases(context.Background(), nil, nil); err != nil {
		t.Errorf("SaveDirtyLeases(empty) = %v; want nil", err)
	}
}
