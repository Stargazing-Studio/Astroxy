package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"go.etcd.io/bbolt"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// GetMany omits missing IDs and uses batched reads when the store supports them.
func GetMany(ctx context.Context, s Store, ids []string) (map[string]model.Proxy, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reader, ok := s.(interface {
		GetMany(context.Context, []string) (map[string]model.Proxy, error)
	}); ok {
		return reader.GetMany(ctx, ids)
	}
	out := make(map[string]model.Proxy, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := s.Get(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, nil
}

func (s *memStore) GetMany(ctx context.Context, ids []string) (map[string]model.Proxy, error) {
	out := make(map[string]model.Proxy, len(ids))
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if p, ok := s.proxies[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

func (s *bboltStore) GetMany(ctx context.Context, ids []string) (map[string]model.Proxy, error) {
	out := make(map[string]model.Proxy, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.bucket)
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, ok := out[id]; ok {
				continue
			}
			if data := b.Get([]byte(id)); data != nil {
				var p model.Proxy
				if err := json.Unmarshal(data, &p); err != nil {
					return err
				}
				out[id] = p
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *sqlStore) GetMany(ctx context.Context, ids []string) (map[string]model.Proxy, error) {
	// Stay below SQLite's older 999-parameter limit.
	const chunkSize = 100
	out := make(map[string]model.Proxy, len(ids))
	for start := 0; start < len(ids); start += chunkSize {
		end := min(start+chunkSize, len(ids))
		args := make([]any, end-start)
		var query strings.Builder
		query.WriteString("SELECT id, data FROM proxies WHERE id IN (")
		for i, id := range ids[start:end] {
			if i > 0 {
				query.WriteByte(',')
			}
			query.WriteString(sqlPlaceholder(s.driver, i+1))
			args[i] = id
		}
		query.WriteByte(')')
		err := func() error {
			rows, err := s.db.QueryContext(ctx, query.String(), args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				var raw []byte
				if err := rows.Scan(&id, &raw); err != nil {
					return err
				}
				var p model.Proxy
				if err := json.Unmarshal(raw, &p); err != nil {
					return err
				}
				out[id] = p
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
