package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"go.etcd.io/bbolt"
)

type Retirement struct {
	Until time.Time `json:"until"`
}

var retirementBucket = []byte("retired_nodes")

// RetireNodes atomically removes unchanged candidates and records their fetch cooldown.
type RetirementStore interface {
	RetireNodes(context.Context, []model.Proxy, time.Time, time.Time) ([]string, error)
	Retirements(context.Context) (map[string]Retirement, error)
}

func retirementMatches(current, candidate model.Proxy) bool {
	return !current.Retained && current.CheckBlockReason() == "" && model.ConfigHashOf(current) == model.ConfigHashOf(candidate) &&
		current.LastCheck.Equal(candidate.LastCheck) && current.LastSuccessAt.Equal(candidate.LastSuccessAt) &&
		current.Alive == candidate.Alive && current.Enabled == candidate.Enabled &&
		current.UserManaged == candidate.UserManaged && current.AutoBlacklisted == candidate.AutoBlacklisted &&
		current.QuarantinedUntil.Equal(candidate.QuarantinedUntil) &&
		current.ProbeFailureStreak == candidate.ProbeFailureStreak &&
		current.ProbeFailureSince.Equal(candidate.ProbeFailureSince) &&
		current.ActiveConnections == candidate.ActiveConnections && current.Status == candidate.Status &&
		current.SourceID == candidate.SourceID && current.Source == candidate.Source
}

func (s *memStore) Retirements(ctx context.Context) (map[string]Retirement, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Retirement, len(s.retired))
	for k, v := range s.retired {
		out[k] = v
	}
	return out, ctx.Err()
}

func (s *memStore) RetireNodes(ctx context.Context, nodes []model.Proxy, until, now time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.retired == nil {
		s.retired = map[string]Retirement{}
	}
	for k, v := range s.retired {
		if !now.Before(v.Until) {
			delete(s.retired, k)
		}
	}
	var removed []string
	for _, p := range nodes {
		if cur, ok := s.proxies[p.ID]; ok && retirementMatches(cur, p) {
			s.retired[model.ConfigHashOf(p)] = Retirement{Until: until}
			delete(s.proxies, p.ID)
			removed = append(removed, p.ID)
		}
	}
	return removed, nil
}

func (s *bboltStore) Retirements(ctx context.Context) (map[string]Retirement, error) {
	out := map[string]Retirement{}
	err := s.db.View(func(tx *bbolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := tx.Bucket(retirementBucket)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			var r Retirement
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			out[string(k)] = r
			return nil
		})
	})
	return out, err
}

func (s *bboltStore) RetireNodes(ctx context.Context, nodes []model.Proxy, until, now time.Time) ([]string, error) {
	var removed []string
	err := s.db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(retirementBucket)
		if err != nil {
			return err
		}
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var r Retirement
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			if !now.Before(r.Until) {
				if err := c.Delete(); err != nil {
					return err
				}
			}
		}
		ps := tx.Bucket(s.bucket)
		for _, p := range nodes {
			if err := ctx.Err(); err != nil {
				return err
			}
			raw := ps.Get([]byte(p.ID))
			if raw == nil {
				continue
			}
			var cur model.Proxy
			if err := json.Unmarshal(raw, &cur); err != nil {
				return err
			}
			if !retirementMatches(cur, p) {
				continue
			}
			data, err := json.Marshal(Retirement{Until: until})
			if err != nil {
				return err
			}
			if err := b.Put([]byte(model.ConfigHashOf(p)), data); err != nil {
				return err
			}
			if err := ps.Delete([]byte(p.ID)); err != nil {
				return err
			}
			removed = append(removed, p.ID)
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

func (s *sqlStore) Retirements(ctx context.Context) (map[string]Retirement, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,data FROM retired_nodes")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Retirement{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var r Retirement
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

func (s *sqlStore) RetireNodes(ctx context.Context, nodes []model.Proxy, until, now time.Time) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var expired []string
	if err := backupTableTx(ctx, tx, "retired_nodes", func(id string, raw []byte) error {
		var r Retirement
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if !now.Before(r.Until) {
			expired = append(expired, id)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	for _, id := range expired {
		if _, err := tx.ExecContext(ctx, "DELETE FROM retired_nodes WHERE id = "+sqlPlaceholder(s.driver, 1), id); err != nil {
			return nil, err
		}
	}
	var removed []string
	for _, p := range nodes {
		var raw []byte
		query := "SELECT data FROM proxies WHERE id = " + sqlPlaceholder(s.driver, 1)
		if s.driver != driverSQLite {
			query += " FOR UPDATE"
		}
		err := tx.QueryRowContext(ctx, query, p.ID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var cur model.Proxy
		if err := json.Unmarshal(raw, &cur); err != nil {
			return nil, err
		}
		if !retirementMatches(cur, p) {
			continue
		}
		result, err := tx.ExecContext(ctx, "DELETE FROM proxies WHERE id = "+sqlPlaceholder(s.driver, 1), p.ID)
		if err != nil {
			return nil, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		data, err := json.Marshal(Retirement{Until: until})
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, sqlUpsert(s.driver, "retired_nodes", false), model.ConfigHashOf(p), data); err != nil {
			return nil, err
		}
		removed = append(removed, p.ID)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return removed, nil
}
