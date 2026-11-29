package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

var ErrQuota = errors.New("client traffic quota exhausted")

const BlockBytes = 64 * 1024

type Account struct {
	ClientID    string     `json:"clientId"`
	PeriodStart time.Time  `json:"periodStart"`
	PeriodEnd   *time.Time `json:"periodEnd,omitempty"`
	Upload      uint64     `json:"upload"`
	Download    uint64     `json:"download"`
	Reserved    uint64     `json:"reserved"`
	Quota       *uint64    `json:"quota,omitempty"`
}
type Ledger struct{ Store store.ProbeStore }

func period(clientID string, p *config.ClientPolicy, now time.Time) (string, Account) {
	a := Account{ClientID: clientID}
	if p != nil {
		a.PeriodStart = p.PeriodStart.UTC()
		a.Quota = p.QuotaBytes
		if p.PeriodDays > 0 {
			step := time.Duration(p.PeriodDays) * 24 * time.Hour
			if now.After(a.PeriodStart) {
				n := now.Sub(a.PeriodStart) / step
				a.PeriodStart = a.PeriodStart.Add(n * step)
			}
			end := a.PeriodStart.Add(step)
			a.PeriodEnd = &end
		}
	}
	return fmt.Sprintf("workbench/usage/%s/%s", clientID, a.PeriodStart.Format(time.RFC3339Nano)), a
}
func read(tx store.ProbeTx, key string, base Account) (Account, error) {
	raw, err := tx.Get(key)
	if errors.Is(err, store.ErrNotFound) {
		return base, nil
	}
	if err != nil {
		return base, err
	}
	var saved Account
	if err = json.Unmarshal(raw, &saved); err != nil {
		return base, err
	}
	saved.Quota = base.Quota
	saved.PeriodEnd = base.PeriodEnd
	return saved, nil
}
func write(tx store.ProbeTx, key string, a Account) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return tx.Put(key, raw)
}
func (l *Ledger) Read(ctx context.Context, id string, p *config.ClientPolicy) (Account, error) {
	key, base := period(id, p, time.Now())
	var out Account
	err := l.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error { var err error; out, err = read(tx, key, base); return err })
	return out, err
}

type Reservation struct {
	mu                  sync.Mutex
	ledger              *Ledger
	key                 string
	base                Account
	remaining, up, down uint64
	closed              bool
}

func (r *Reservation) Update(ctx context.Context, p *config.ClientPolicy) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	key, base := period(r.base.ClientID, p, time.Now())
	sameQuota := base.Quota == nil && r.base.Quota == nil || base.Quota != nil && r.base.Quota != nil && *base.Quota == *r.base.Quota
	if key == r.key && sameQuota {
		return nil
	}
	if err := r.settle(ctx, 0); err != nil {
		return err
	}
	r.key = key
	r.base = base
	return nil
}

func (l *Ledger) Open(id string, p *config.ClientPolicy) *Reservation {
	key, base := period(id, p, time.Now())
	return &Reservation{ledger: l, key: key, base: base}
}
func (r *Reservation) settle(ctx context.Context, want uint64) error {
	var granted uint64
	err := r.ledger.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		a, err := read(tx, r.key, r.base)
		if err != nil {
			return err
		}
		settled := r.up + r.down
		if settled > a.Reserved || r.up > math.MaxUint64-a.Upload || r.down > math.MaxUint64-a.Download {
			return errors.New("invalid usage settlement")
		}
		a.Reserved -= settled
		a.Upload += r.up
		a.Download += r.down
		if want == 0 {
			if r.remaining > a.Reserved {
				return errors.New("invalid usage reservation")
			}
			a.Reserved -= r.remaining
		} else {
			available := uint64(math.MaxUint64) - a.Reserved - a.Upload - a.Download
			if a.Quota != nil {
				used := a.Upload + a.Download + a.Reserved
				if used >= *a.Quota {
					available = 0
				} else {
					available = *a.Quota - used
				}
			}
			granted = min(want, available)
			a.Reserved += granted
		}
		return write(tx, r.key, a)
	})
	if err != nil {
		return err
	}
	r.up, r.down = 0, 0
	if want == 0 {
		r.remaining = 0
	} else {
		r.remaining += granted
	}
	return nil
}
func (r *Reservation) Take(ctx context.Context, n int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, ErrQuota
	}
	if r.remaining == 0 {
		block := uint64(BlockBytes)
		if r.base.Quota == nil {
			block = 4 * 1024 * 1024
		}
		if err := r.settle(ctx, block); err != nil {
			return 0, err
		}
	}
	allowed := min(uint64(n), r.remaining)
	if allowed == 0 {
		return 0, ErrQuota
	}
	r.remaining -= allowed
	return int(allowed), nil
}
func (r *Reservation) Record(allowed, written int, upload bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.remaining += uint64(allowed - written)
	if upload {
		r.up += uint64(written)
	} else {
		r.down += uint64(written)
	}
}
func (r *Reservation) Close(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	return r.settle(ctx, 0)
}

func PeriodEnd(p *config.ClientPolicy, now time.Time) *time.Time {
	_, account := period("", p, now)
	return account.PeriodEnd
}
