package usage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestLedgerReservationSettlementAndCrash(t *testing.T) {
	for _, driver := range []string{"bbolt", "sqlite"} {
		t.Run(driver, func(t *testing.T) {
			st, err := store.Open(config.StoreConfig{Driver: driver, Path: filepath.Join(t.TempDir(), "usage.db"), DSN: filepath.Join(t.TempDir(), "usage-sql.db")})
			require.NoError(t, err)
			defer st.Close()
			l := &Ledger{Store: st}
			quota := uint64(100)
			policy := &config.ClientPolicy{QuotaBytes: &quota, PeriodStart: time.Now().UTC().Truncate(time.Hour)}
			ctx := context.Background()
			first := l.Open("client", policy)
			n, err := first.Take(ctx, 80)
			require.NoError(t, err)
			require.Equal(t, 80, n)
			first.Record(n, 40, true)
			second := l.Open("client", policy)
			_, err = second.Take(ctx, 10)
			require.ErrorIs(t, err, ErrQuota)
			require.NoError(t, first.Close(ctx))
			n, err = second.Take(ctx, 80)
			require.NoError(t, err)
			require.Equal(t, 60, n)
			second.Record(n, 20, false)
			// A new ledger keeps the unconfirmed reservation charged.
			restarted := &Ledger{Store: st}
			account, err := restarted.Read(ctx, "client", policy)
			require.NoError(t, err)
			require.EqualValues(t, 40, account.Upload)
			require.EqualValues(t, 60, account.Reserved)
			third := restarted.Open("client", policy)
			_, err = third.Take(ctx, 1)
			require.ErrorIs(t, err, ErrQuota)
			require.NoError(t, second.Close(ctx))
			account, err = l.Read(ctx, "client", policy)
			require.NoError(t, err)
			require.Zero(t, account.Reserved)
			require.EqualValues(t, 20, account.Download)
		})
	}
}

func TestLedgerPolicyChangeRefundsReservation(t *testing.T) {
	l := &Ledger{Store: store.NewMemStore()}
	quota := uint64(1000)
	p := &config.ClientPolicy{QuotaBytes: &quota, PeriodStart: time.Now().UTC()}
	r := l.Open("client", p)
	ctx := context.Background()
	n, err := r.Take(ctx, 80)
	require.NoError(t, err)
	r.Record(n, 80, true)
	lower := uint64(90)
	updated := *p
	updated.QuotaBytes = &lower
	require.NoError(t, r.Update(ctx, &updated))
	n, err = r.Take(ctx, 80)
	require.NoError(t, err)
	require.Equal(t, 10, n)
	r.Record(n, n, false)
	require.NoError(t, r.Close(ctx))
}

func TestBandwidthSharedBudgetIsCancelable(t *testing.T) {
	b := &Bandwidth{}
	require.NoError(t, b.Wait(context.Background(), 32768, 1))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, b.Wait(ctx, 32768, 1), context.DeadlineExceeded)
}

func TestUnlimitedReservationBatchesAndSettlesExactBytes(t *testing.T) {
	l := &Ledger{Store: store.NewMemStore()}
	ctx := context.Background()
	r := l.Open("unlimited", nil)
	for range 8 {
		n, err := r.Take(ctx, 32768)
		require.NoError(t, err)
		r.Record(n, n, true)
	}
	a, err := l.Read(ctx, "unlimited", nil)
	require.NoError(t, err)
	require.EqualValues(t, 4*1024*1024, a.Reserved)
	require.Zero(t, a.Upload)
	require.NoError(t, r.Close(ctx))
	a, err = l.Read(ctx, "unlimited", nil)
	require.NoError(t, err)
	require.EqualValues(t, 8*32768, a.Upload)
	require.Zero(t, a.Reserved)
}
