package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"go.etcd.io/bbolt"
)

// ProbeTx stores coordinator records. Callbacks must not call back into Store.
type ProbeTx interface {
	Get(string) ([]byte, error)
	Put(string, []byte) error
	Delete(string) error
	List(string) (map[string]json.RawMessage, error)
}

type ProbeStore interface {
	ProbeTransaction(context.Context, bool, func(ProbeTx) error) error
}

type revisionTx struct {
	ProbeTx
	changed bool
}

func (t *revisionTx) changedKey(key string) {
	if strings.HasPrefix(key, "agent/") || strings.HasPrefix(key, "result/") || strings.HasPrefix(key, "workbench/selection/") {
		t.changed = true
	}
}
func (t *revisionTx) Put(key string, value []byte) error {
	if err := t.ProbeTx.Put(key, value); err != nil {
		return err
	}
	t.changedKey(key)
	return nil
}
func (t *revisionTx) Delete(key string) error {
	if err := t.ProbeTx.Delete(key); err != nil {
		return err
	}
	t.changedKey(key)
	return nil
}
func (t *revisionTx) Scan(prefix string, visit func(string, []byte) error) error {
	return WalkProbes(context.Background(), t.ProbeTx, prefix, visit)
}

// WalkProbes lends each value until the callback returns; callbacks must not mutate the transaction or value.
func WalkProbes(ctx context.Context, tx ProbeTx, prefix string, visit func(string, []byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	check := func(key string, raw []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return visit(key, raw)
	}
	if scanner, ok := tx.(interface {
		Scan(string, func(string, []byte) error) error
	}); ok {
		if err := scanner.Scan(prefix, check); err != nil {
			return err
		}
		return ctx.Err()
	}
	rows, err := tx.List(prefix)
	if err != nil {
		return err
	}
	for key, raw := range rows {
		if err := check(key, raw); err != nil {
			return err
		}
	}
	return ctx.Err()
}

var probeBucket = []byte("probe_data")

type boltProbeTx struct{ bucket *bbolt.Bucket }

func (t boltProbeTx) Get(key string) ([]byte, error) {
	if t.bucket == nil {
		return nil, ErrNotFound
	}
	v := t.bucket.Get([]byte(key))
	if v == nil {
		return nil, ErrNotFound
	}
	return bytes.Clone(v), nil
}
func (t boltProbeTx) Put(k string, v []byte) error { return t.bucket.Put([]byte(k), v) }
func (t boltProbeTx) Delete(k string) error        { return t.bucket.Delete([]byte(k)) }
func (t boltProbeTx) List(prefix string) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	err := t.Scan(prefix, func(key string, raw []byte) error {
		out[key] = bytes.Clone(raw)
		return nil
	})
	return out, err
}
func (t boltProbeTx) Scan(prefix string, visit func(string, []byte) error) error {
	if t.bucket == nil {
		return nil
	}
	c := t.bucket.Cursor()
	p := []byte(prefix)
	for k, v := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, v = c.Next() {
		if err := visit(string(k), v); err != nil {
			return err
		}
	}
	return nil
}
func (s *bboltStore) ProbeTransaction(ctx context.Context, write bool, fn func(ProbeTx) error) error {
	f := func(tx *bbolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := tx.Bucket(probeBucket)
		if write {
			var err error
			b, err = tx.CreateBucketIfNotExists(probeBucket)
			if err != nil {
				return err
			}
		}
		tracked := &revisionTx{ProbeTx: boltProbeTx{b}}
		if err := fn(tracked); err != nil {
			return err
		}
		if write && tracked.changed {
			if err := bumpRecordRevision(boltProbeTx{b}); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	if write {
		return s.db.Update(f)
	}
	return s.db.View(f)
}

type memProbeTx struct {
	records map[string]json.RawMessage
	write   bool
}

func (t memProbeTx) Get(k string) ([]byte, error) {
	v, ok := t.records[k]
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(v), nil
}
func (t memProbeTx) Put(k string, v []byte) error {
	if !t.write {
		return errors.New("read-only transaction")
	}
	t.records[k] = bytes.Clone(v)
	return nil
}
func (t memProbeTx) Delete(k string) error {
	if !t.write {
		return errors.New("read-only transaction")
	}
	delete(t.records, k)
	return nil
}
func (t memProbeTx) List(prefix string) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	err := t.Scan(prefix, func(key string, raw []byte) error {
		out[key] = bytes.Clone(raw)
		return nil
	})
	return out, err
}
func (t memProbeTx) Scan(prefix string, visit func(string, []byte) error) error {
	for key, raw := range t.records {
		if strings.HasPrefix(key, prefix) {
			if err := visit(key, raw); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *memStore) ProbeTransaction(ctx context.Context, write bool, fn func(ProbeTx) error) error {
	if write {
		s.mu.Lock()
		defer s.mu.Unlock()
	} else {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	records := s.probes
	if write {
		records = map[string]json.RawMessage{}
		for k, v := range s.probes {
			records[k] = v
		}
	}
	tracked := &revisionTx{ProbeTx: memProbeTx{records, write}}
	if err := fn(tracked); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if write {
		if tracked.changed {
			if err := bumpRecordRevision(memProbeTx{records, true}); err != nil {
				return err
			}
		}
		s.probes = records
	}
	return nil
}

type sqlProbeTx struct {
	tx     *sql.Tx
	ctx    context.Context
	driver string
	write  bool
}

func (t sqlProbeTx) Get(k string) ([]byte, error) {
	var raw []byte
	err := t.tx.QueryRowContext(t.ctx, "SELECT data FROM probe_data WHERE id = "+sqlPlaceholder(t.driver, 1), k).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return raw, err
}
func (t sqlProbeTx) Put(k string, v []byte) error {
	if !t.write {
		return errors.New("read-only transaction")
	}
	_, err := t.tx.ExecContext(t.ctx, sqlUpsert(t.driver, "probe_data", false), k, v)
	return err
}
func (t sqlProbeTx) Delete(k string) error {
	if !t.write {
		return errors.New("read-only transaction")
	}
	_, err := t.tx.ExecContext(t.ctx, "DELETE FROM probe_data WHERE id = "+sqlPlaceholder(t.driver, 1), k)
	return err
}
func (t sqlProbeTx) List(prefix string) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	err := t.Scan(prefix, func(key string, raw []byte) error {
		out[key] = bytes.Clone(raw)
		return nil
	})
	return out, err
}
func (t sqlProbeTx) Scan(prefix string, visit func(string, []byte) error) error {
	rows, err := t.tx.QueryContext(t.ctx, "SELECT id,data FROM probe_data WHERE id >= "+sqlPlaceholder(t.driver, 1)+" AND id < "+sqlPlaceholder(t.driver, 2)+" ORDER BY id", prefix, prefix+"~")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw sql.RawBytes
		if err := rows.Scan(&key, &raw); err != nil {
			return err
		}
		if err := visit(key, raw); err != nil {
			return err
		}
	}
	return rows.Err()
}
func (s *sqlStore) ProbeTransaction(ctx context.Context, write bool, fn func(ProbeTx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if write {
		// Shared SQL coordinators serialize claims before reading task state.
		if _, err = tx.ExecContext(ctx, sqlUpsert(s.driver, "metadata", false), "probe_lock", []byte("true")); err != nil {
			return err
		}
	}
	tracked := &revisionTx{ProbeTx: sqlProbeTx{tx, ctx, s.driver, write}}
	if err = fn(tracked); err != nil {
		return err
	}
	if write && tracked.changed {
		if err = bumpRecordRevision(sqlProbeTx{tx, ctx, s.driver, true}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func bumpRecordRevision(tx ProbeTx) error {
	raw, err := tx.Get("workbench/revision")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	var revision uint64
	if len(raw) > 0 {
		revision, err = strconv.ParseUint(string(raw), 10, 64)
		if err != nil {
			return err
		}
	}
	return tx.Put("workbench/revision", []byte(strconv.FormatUint(revision+1, 10)))
}

func RecordRevision(ctx context.Context, st ProbeStore) (uint64, error) {
	var revision uint64
	err := st.ProbeTransaction(ctx, false, func(tx ProbeTx) error {
		raw, err := tx.Get("workbench/revision")
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		revision, err = strconv.ParseUint(string(raw), 10, 64)
		return err
	})
	return revision, err
}
