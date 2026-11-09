package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/go-sql-driver/mysql"
	"go.etcd.io/bbolt"
)

var ErrLastAdmin = errors.New("cannot remove the last admin")
var ErrUserIdentityChanged = errors.New("account identity cannot be changed")
var ErrUserChanged = errors.New("account changed; reload and try again")

func cloneUser(u User) User {
	u.BackupCodes = append([]string(nil), u.BackupCodes...)
	return u
}

func applyUserChange(users map[string]User, id string, change func(*User) (*User, error)) (*User, error) {
	if id == "" {
		return nil, ErrEmptyUserID
	}
	previous, exists := users[id]
	var current *User
	if exists {
		copy := cloneUser(previous)
		current = &copy
	}
	next, err := change(current)
	if err != nil {
		return nil, err
	}
	if next != nil {
		if next.ID != id || (exists && (next.Username != previous.Username || !next.CreatedAt.Equal(previous.CreatedAt))) {
			return nil, ErrUserIdentityChanged
		}
		if next.Username == "" {
			return nil, ErrEmptyUsername
		}
		for otherID, u := range users {
			if otherID != id && u.Username == next.Username {
				return nil, ErrUsernameTaken
			}
		}
	}
	if exists && previous.Role == RoleAdmin && !previous.Disabled && (next == nil || next.Role != RoleAdmin || next.Disabled) {
		others := 0
		for otherID, u := range users {
			if otherID != id && u.Role == RoleAdmin && !u.Disabled {
				others++
			}
		}
		if others == 0 {
			return nil, ErrLastAdmin
		}
	}
	if next != nil {
		if !exists || next.PasswordHash != previous.PasswordHash || !next.PasswordChangedAt.Equal(previous.PasswordChangedAt) || (previous.TotpEnabled && (!next.TotpEnabled || next.TotpSecret != previous.TotpSecret)) || next.SessionVersion != previous.SessionVersion || (!previous.Disabled && next.Disabled) {
			next.SessionVersion = rand.Text()
		} else {
			next.SessionVersion = previous.SessionVersion
		}
		copy := cloneUser(*next)
		return &copy, nil
	}
	return nil, nil
}

func (s *memStore) ChangeUser(ctx context.Context, id string, change func(*User) (*User, error)) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	next, err := applyUserChange(s.users, id, change)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if next == nil {
		delete(s.users, id)
	} else {
		s.users[id] = cloneUser(*next)
	}
	return next, nil
}

func (s *bboltStore) ChangeUser(ctx context.Context, id string, change func(*User) (*User, error)) (*User, error) {
	var result *User
	err := s.db.Update(func(tx *bbolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		bucket := tx.Bucket(userBucket)
		users := make(map[string]User)
		if err := bucket.ForEach(func(k, v []byte) error {
			var u User
			if err := json.Unmarshal(v, &u); err != nil {
				return err
			}
			users[string(k)] = u
			return nil
		}); err != nil {
			return err
		}
		next, err := applyUserChange(users, id, change)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		result = next
		if next == nil {
			return bucket.Delete([]byte(id))
		}
		data, err := json.Marshal(next)
		if err != nil {
			return err
		}
		return bucket.Put([]byte(id), data)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *sqlStore) ChangeUser(ctx context.Context, id string, change func(*User) (*User, error)) (result *User, resultErr error) {
	defer func() { resultErr = userTransactionError(resultErr) }()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT id, data FROM users")
	if err != nil {
		return nil, err
	}
	users := make(map[string]User)
	for rows.Next() {
		var key string
		var raw []byte
		var u User
		if err = rows.Scan(&key, &raw); err != nil {
			break
		}
		if err = json.Unmarshal(raw, &u); err != nil {
			break
		}
		users[key] = u
	}
	if err == nil {
		err = rows.Err()
	}
	closeErr := rows.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	next, err := applyUserChange(users, id, change)
	if err != nil {
		return nil, err
	}
	if next == nil {
		_, err = tx.ExecContext(ctx, "DELETE FROM users WHERE id = "+sqlPlaceholder(s.driver, 1), id)
	} else {
		var data []byte
		data, err = json.Marshal(next)
		if err == nil {
			_, err = tx.ExecContext(ctx, s.upsertUser, id, data)
		}
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return next, nil
}

func userTransactionError(err error) error {
	if err == nil {
		return nil
	}
	var state interface{ SQLState() string }
	if errors.As(err, &state) && (state.SQLState() == "40001" || state.SQLState() == "40P01") {
		return ErrUserChanged
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && (mysqlErr.Number == 1213 || mysqlErr.Number == 1205) {
		return ErrUserChanged
	}
	var sqliteErr interface{ Code() int }
	if errors.As(err, &sqliteErr) && (sqliteErr.Code()&255 == 5 || sqliteErr.Code()&255 == 6) {
		return ErrUserChanged
	}
	return err
}
