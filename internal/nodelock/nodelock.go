// Package nodelock provides a single process-wide mutual-exclusion guard for
// node read-modify-write sequences that span packages.
//
// Both internal/api (persistProbe) and internal/scheduler (persistCheckedBatch,
// saveFetched) re-read a node's CURRENT record, merge a subset of fields, and
// write it back. Because they live in different packages their private mutexes
// never excluded each other, so a writeback landing between another path's Get
// and Save clobbered it — Raw/Transport/Name/credentials reverted to the
// reader's pre-fetch snapshot. One Guard, constructed in main and injected into
// both, makes every such sequence mutually exclusive.
//
// The type is deliberately a leaf (it imports nothing from this module) so both
// packages can depend on it without an import cycle and without putting a lock
// on the store.Store interface, which every store implementation and test
// double would then have to carry.
package nodelock

import "sync"

// Guard serializes node read-modify-write sequences across packages. The zero
// value is usable and behaves like a fresh New(). A nil *Guard is a no-op so
// callers that build a struct literal without wiring the guard (narrow unit
// tests) keep working; production always allocates one in main and injects the
// SAME instance into both the api server and the scheduler.
type Guard struct {
	mu sync.Mutex
}

// New returns a fresh, independent guard. Construct exactly one per process and
// share it between the api server and the scheduler.
func New() *Guard { return &Guard{} }

// Lock acquires the guard. Safe on a nil receiver (no-op).
func (g *Guard) Lock() {
	if g != nil {
		g.mu.Lock()
	}
}

// Unlock releases the guard. Safe on a nil receiver (no-op).
func (g *Guard) Unlock() {
	if g != nil {
		g.mu.Unlock()
	}
}
