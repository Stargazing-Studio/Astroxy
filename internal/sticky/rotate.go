package sticky

import "errors"

func (t *LeaseTable) MoveAccount(oldKey, newKey string) {
	if oldKey == newKey {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	value, exists := t.table.Load(oldKey)
	if !exists {
		return
	}
	if _, exists = t.table.Load(newKey); exists {
		return
	}
	t.table.Store(newKey, value)
	t.table.Delete(oldKey)
	t.markDirty(newKey, dirtyUpsert)
	t.markDirty(oldKey, dirtyDelete)
}

var ErrRotateConflict = errors.New("lease changed or no different known exit is available")

func (t *LeaseTable) Rotate(account, id string, expected uint64, idempotency string, nodes []Node, nowNs int64) (Lease, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	value, ok := t.table.Load(account)
	if !ok {
		return Lease{}, ErrRotateConflict
	}
	old := value.(Lease)
	if old.ID != id || old.ExpiryNs <= nowNs {
		return old, ErrRotateConflict
	}
	if idempotency != "" && old.RotationKey == idempotency && old.Generation == expected+1 {
		return old, nil
	}
	if old.Generation != expected || old.EgressIP == "" {
		return old, ErrRotateConflict
	}
	var selected Node
	for _, n := range nodes {
		if n.EgressIP != "" && n.EgressIP != old.EgressIP {
			selected = n
			break
		}
	}
	if selected.ID == "" {
		return old, ErrRotateConflict
	}
	t.loads.Dec(old.EgressIP)
	old.NodeID = selected.ID
	old.EgressIP = selected.EgressIP
	old.Generation++
	old.RotationKey = idempotency
	old.LastAccessedNs = nowNs
	t.loads.Inc(old.EgressIP)
	t.table.Store(account, old)
	t.markDirty(account, dirtyUpsert)
	return old, nil
}
