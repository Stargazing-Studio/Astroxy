package sticky

import "context"

// LeaseStore persists leases across restarts. Implementations must be safe
// for concurrent use. All methods are best-effort: persistence is a weak cache
// (leases are runtime state and can be rebuilt by re-selecting nodes), so a
// failed Save/Load is not fatal to the sticky kernel — it only means the next
// process start begins with an empty lease table.
//
// The contract is full-snapshot replace semantics:
//   - SaveLeases replaces the entire persisted lease set with the given slice.
//   - LoadLeases returns every persisted lease (empty slice if none).
//
// Account key handling: the account a lease belongs to is NOT stored on the
// Lease value in memory (the LeaseTable keys its sync.Map by account). For a
// snapshot to round-trip, the account must travel with the lease. Persist
// stamps Lease.Account from the map key before saving; Restore reads
// Lease.Account to rebuild the keyed table. Persisted leases therefore carry
// a non-empty Account; in-memory leases freshly created by the decision path
// have Account="" (it is re-stamped on the next Persist).
type LeaseStore interface {
	// SaveLeases replaces the entire persisted lease set with leases (full
	// snapshot). An empty (or nil) slice clears the store. Implementations
	// must not assume leases are ordered.
	SaveLeases(ctx context.Context, leases []Lease) error
	// LoadLeases returns all persisted leases. The returned slice is non-nil
	// but may be empty when the store holds no leases.
	LoadLeases(ctx context.Context) ([]Lease, error)
	// SaveDirtyLeases applies an incremental change set in one transaction:
	// it upserts each lease in upserts (keyed by Lease.Account) and deletes
	// each account key in deletes, without clearing keys not mentioned. This
	// is the incremental flush path (O(D)) complement to SaveLeases' full
	// snapshot replace (O(N)). An account must not appear in both slices; the
	// caller (LeaseTable.PersistDirty) guarantees latest-wins deduplication.
	// Empty upserts+deletes is a no-op that still reports nil.
	SaveDirtyLeases(ctx context.Context, upserts []Lease, deletes []string) error
}
