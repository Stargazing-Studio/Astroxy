package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"math"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestInvalidBulkSaveDoesNotPartiallyApply(t *testing.T) {
	for _, backend := range []string{"mem", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store
			var err error
			path := filepath.Join(t.TempDir(), "bulk.db")
			switch backend {
			case "mem":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(path)
			case "sqlite":
				st, err = OpenSQLStore(backend, path)
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			ctx := context.Background()
			original := model.Proxy{ID: "existing", Name: "keep"}
			require.NoError(t, st.Save(ctx, original))
			err = st.BulkSave(ctx, []model.Proxy{{ID: original.ID, Name: "changed"}, {ID: "new"}, {}})
			require.ErrorIs(t, err, ErrEmptyProxyID)
			got, err := st.Get(ctx, original.ID)
			require.NoError(t, err)
			assert.Equal(t, original, got)
			_, err = st.Get(ctx, "new")
			assert.ErrorIs(t, err, ErrNotFound)
			if backend != "mem" {
				err = st.BulkSave(ctx, []model.Proxy{{ID: original.ID, Name: "changed"}, {ID: "bad", SpeedKBps: math.NaN()}})
				require.Error(t, err)
				got, err = st.Get(ctx, original.ID)
				require.NoError(t, err)
				assert.Equal(t, original, got)
			}
		})
	}
}

var errTestBeginDenied = errors.New("transaction unavailable")

type deniedTxConnector struct{ writes *atomic.Int64 }
type deniedTxDriver struct{}
type deniedTxConn struct{ writes *atomic.Int64 }

func (c deniedTxConnector) Connect(context.Context) (driver.Conn, error) {
	return deniedTxConn{c.writes}, nil
}
func (deniedTxConnector) Driver() driver.Driver { return deniedTxDriver{} }
func (deniedTxDriver) Open(string) (driver.Conn, error) {
	return nil, errTestBeginDenied
}
func (deniedTxConn) Prepare(string) (driver.Stmt, error) { return nil, errTestBeginDenied }
func (deniedTxConn) Close() error                        { return nil }
func (deniedTxConn) Begin() (driver.Tx, error)           { return nil, errTestBeginDenied }
func (c deniedTxConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	c.writes.Add(1)
	return driver.RowsAffected(1), nil
}

func TestSQLBulkSaveDoesNotFallBackAfterBeginFailure(t *testing.T) {
	var writes atomic.Int64
	db := sql.OpenDB(deniedTxConnector{&writes})
	t.Cleanup(func() { _ = db.Close() })
	st := &sqlStore{db: db, driver: driverSQLite, upsertProxy: sqlUpsert(driverSQLite, "proxies", true)}
	err := st.BulkSave(context.Background(), []model.Proxy{{ID: "node"}})
	assert.ErrorIs(t, err, errTestBeginDenied)
	assert.Zero(t, writes.Load())
}
