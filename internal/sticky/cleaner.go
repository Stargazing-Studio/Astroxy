package sticky

import (
	"math/rand"
	"sync"
	"time"
)

// LeaseCleaner periodically sweeps the LeaseTable for expired leases and
// deletes them. It is a scanloop-style cleaner: a fixed base interval plus a
// random jitter to avoid synchronization with other periodic work. The sweep
// double-checks expiry under the table mutex before deleting, so a lease that
// was touched (renewed) between the scan and the delete is not removed.
//
// The cleaner is safe to Start once and Stop once; calling Stop without Start
// or twice is a no-op.
type LeaseCleaner struct {
	table    *LeaseTable
	interval time.Duration // base sweep interval (e.g. 13s)
	jitter   time.Duration // random 0..jitter added to each interval (e.g. 4s)

	mu     sync.Mutex // guards start/stop transitions and the fields below
	stopCh chan struct{}
	done   chan struct{}
}

// NewLeaseCleaner constructs a cleaner. interval and jitter must be positive;
// zero values fall back to safe defaults (13s base, 4s jitter) to avoid a busy
// loop or a never-firing ticker.
func NewLeaseCleaner(table *LeaseTable, interval, jitter time.Duration) *LeaseCleaner {
	if interval <= 0 {
		interval = 13 * time.Second
	}
	if jitter < 0 {
		jitter = 0
	}
	return &LeaseCleaner{
		table:    table,
		interval: interval,
		jitter:   jitter,
	}
}

// Start launches the background sweep goroutine. It is idempotent: a second
// call returns without starting another goroutine. Use the same cleaner's
// Stop to terminate it.
func (c *LeaseCleaner) Start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopCh != nil {
		return // already running
	}
	stopCh := make(chan struct{})
	done := make(chan struct{})
	c.stopCh = stopCh
	c.done = done
	go c.loop(stopCh, done)
}

// Stop signals the sweep goroutine to exit and waits for it. It is safe to
// call without Start, or to call multiple times (subsequent calls are no-ops
// once the goroutine has exited).
func (c *LeaseCleaner) Stop() {
	c.mu.Lock()
	stopCh := c.stopCh
	done := c.done
	c.stopCh = nil
	c.done = nil
	c.mu.Unlock()
	if stopCh == nil {
		return
	}
	close(stopCh)
	<-done
}

// loop is the background scanloop. It fires on a jittered ticker. Real wall
// time is used here; cleanOnce is injectable for deterministic tests.
//
// stopCh and done are captured by value at goroutine start so that Stop can
// safely nil out the struct fields without racing with this loop's reads: the
// loop only ever touches its local copies.
func (c *LeaseCleaner) loop(stopCh, done chan struct{}) {
	defer close(done)
	for {
		// Wait for the next tick or stop, whichever comes first.
		next := c.interval
		if c.jitter > 0 {
			next += time.Duration(rand.Int63n(int64(c.jitter + 1)))
		}
		select {
		case <-stopCh:
			return
		case <-time.After(next):
		}
		c.cleanOnce(time.Now().UnixNano())
	}
}

// cleanOnce performs a single sweep: it reads all leases, and for each whose
// ExpiryNs < nowNs it re-checks under the table mutex and deletes it if still
// expired. The double-check prevents deleting a lease that was touched or
// recreated between the Range and the delete. Returns the number of leases
// actually deleted.
//
// This method is safe to call directly from tests (it does not touch the
// goroutine state).
func (c *LeaseCleaner) cleanOnce(nowNs int64) int {
	deleted := 0
	for _, l := range c.table.AllLeases() {
		if l.ExpiryNs >= nowNs {
			continue
		}
		// Double-check under the table mutex: the lease may have been
		// renewed (TouchLease) or replaced (decideStickyLease) between the
		// AllLeases snapshot and now. If it was replaced with a fresh
		// lease, DeleteLease would wrongly drop the new lease's IP
		// counter; so we re-Load and only delete if the stored lease is
		// still the expired one.
		if c.tryDeleteExpiredLocked(l, nowNs) {
			deleted++
		}
	}
	return deleted
}

// tryDeleteExpiredLocked re-loads the lease for the same account and node and
// deletes it only if it is still the same expired lease. It uses the table
// mutex to make the load-check-delete atomic with respect to the decision
// path. Returns true if a lease was actually deleted.
//
// We identify "the same lease" by (NodeID, EgressIP, ExpiryNs, CreatedAtNs):
// if any of these changed, the slot was reused for a different lease and we
// must not delete it. This is defensive: the decision path also runs under
// the mutex, so the check is consistent.
func (c *LeaseCleaner) tryDeleteExpiredLocked(candidate Lease, nowNs int64) bool {
	// We don't have the account key on the Lease value. Walk the map under
	// the mutex to find the matching expired lease and delete it in the
	// same atomic step. The mutex also blocks the decision path, so the
	// lease cannot be touched/recreated while we are checking.
	c.table.mu.Lock()
	defer c.table.mu.Unlock()

	var foundAccount string
	var foundLease Lease
	c.table.table.Range(func(k, v any) bool {
		l := v.(Lease)
		if l.NodeID == candidate.NodeID &&
			l.EgressIP == candidate.EgressIP &&
			l.ExpiryNs == candidate.ExpiryNs &&
			l.CreatedAtNs == candidate.CreatedAtNs {
			foundAccount = k.(string)
			foundLease = l
			return false
		}
		return true
	})
	if foundAccount == "" {
		return false
	}
	if foundLease.ExpiryNs >= nowNs {
		// Renewed between the snapshot and the lock; leave it alone.
		return false
	}
	c.table.loads.Dec(foundLease.EgressIP)
	c.table.table.Delete(foundAccount)
	c.table.markDirty(foundAccount, dirtyDelete)
	return true
}
