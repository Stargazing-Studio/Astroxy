package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"go.etcd.io/bbolt"
	"strings"
)

const queryCountry = "CASE WHEN json_valid(data) THEN COALESCE(NULLIF(upper(replace(replace(json_extract(data,'$.Country'),'ſ','s'),'K','k')),''),'UNKNOWN') END"
const queryScheme = "CASE WHEN json_valid(data) THEN COALESCE(json_extract(data,'$.Scheme'),'') END"
const queryPinned = "CASE WHEN json_valid(data) THEN COALESCE(json_extract(data,'$.pinned'),0) ELSE 0 END"

func (s *sqlStore) queryNodes(ctx context.Context, q NodeQuery) (NodePage, bool, error) {
	f := q.Filter
	if q.PinnedFirst && s.driver != driverSQLite {
		return NodePage{}, false, nil
	}
	if f.Region != "" || f.Status != "" || f.Tier != "" || f.Search != "" || f.Source != "" || f.SourceID != "" || f.Anonymity != "" || f.Alive != nil || f.Enabled != nil {
		return NodePage{}, false, nil
	}
	if (f.Country != "" || f.Scheme != "") && s.driver != driverSQLite {
		return NodePage{}, false, nil
	}
	for _, c := range f.Country {
		if c > 127 {
			return NodePage{}, false, nil
		}
	}
	clauses := []string{}
	args := []any{}
	if f.Country != "" {
		clauses = append(clauses, queryCountry+" = ?")
		args = append(args, strings.ToUpper(f.Country))
	}
	if f.Scheme != "" {
		clauses = append(clauses, queryScheme+" = ?")
		args = append(args, f.Scheme)
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return NodePage{}, true, err
	}
	defer tx.Rollback()
	page := NodePage{Items: []model.Proxy{}}
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM proxies"+where, args...).Scan(&page.Total); err != nil {
		return page, true, err
	}
	order := "ASC"
	if q.Descending {
		order = "DESC"
	}
	ordering := "id " + order
	if q.PinnedFirst {
		ordering = queryPinned + " DESC, " + ordering
	}
	query := "SELECT data FROM proxies" + where + " ORDER BY " + ordering + " LIMIT " + sqlPlaceholder(s.driver, len(args)+1) + " OFFSET " + sqlPlaceholder(s.driver, len(args)+2)
	args = append(args, q.Limit, q.Offset)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return page, true, err
	}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return page, true, err
		}
		var p model.Proxy
		if err = json.Unmarshal(raw, &p); err != nil {
			rows.Close()
			return page, true, err
		}
		page.Items = append(page.Items, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, true, err
	}
	return page, true, tx.Commit()
}

func (s *bboltStore) queryNodes(ctx context.Context, q NodeQuery) (NodePage, bool, error) {
	if q.PinnedFirst || q.Filter != (Filter{}) {
		return NodePage{}, false, nil
	}
	page := NodePage{Items: []model.Proxy{}}
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(s.bucket)
		page.Total = b.Stats().KeyN
		c := b.Cursor()
		key, raw := c.First()
		if q.Descending {
			key, raw = c.Last()
		}
		index := 0
		for key != nil && len(page.Items) < q.Limit {
			if err := ctx.Err(); err != nil {
				return err
			}
			if index >= q.Offset {
				var p model.Proxy
				if err := json.Unmarshal(raw, &p); err != nil {
					return err
				}
				page.Items = append(page.Items, p)
			}
			index++
			if q.Descending {
				key, raw = c.Prev()
			} else {
				key, raw = c.Next()
			}
		}
		return nil
	})
	return page, true, err
}
