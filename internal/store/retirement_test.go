package store

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestRetirementAtomicityCooldownAndBackup(t *testing.T) {
	for _, backend := range []string{"memory", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			var st Store
			var err error
			switch backend {
			case "memory":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "pool.db"))
			case "sqlite":
				st, err = OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "pool.db"))
			}
			require.NoError(t, err)
			defer st.Close()
			now := time.Now().UTC().Truncate(time.Second)
			p := model.Proxy{ID: "node", Host: "proxy.example", Port: 8080, Scheme: "http", Enabled: true, LastCheck: now, ProbeFailureStreak: 3, ProbeFailureSince: now.Add(-time.Hour)}
			require.NoError(t, st.Save(ctx, p))
			stale := p
			stale.LastCheck = now.Add(-time.Second)
			removed, err := st.RetireNodes(ctx, []model.Proxy{stale}, now.Add(time.Hour), now)
			require.NoError(t, err)
			require.Empty(t, removed)
			managed := p
			managed.UserManaged = true
			require.NoError(t, st.Save(ctx, managed))
			removed, err = st.RetireNodes(ctx, []model.Proxy{p}, now.Add(time.Hour), now)
			require.NoError(t, err)
			require.Empty(t, removed, "manual takeover must invalidate an old cleanup candidate")
			blocked := p
			blocked.Observation = &model.ProbeObservation{CheckedAt: now.Add(time.Second), Skipped: "policy_blocked"}
			require.NoError(t, st.Save(ctx, blocked))
			removed, err = st.RetireNodes(ctx, []model.Proxy{p}, now.Add(time.Hour), now)
			require.NoError(t, err)
			require.Empty(t, removed, "a skipped attempt must invalidate an old cleanup candidate")
			require.NoError(t, st.Save(ctx, p))
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			_, err = st.RetireNodes(cancelled, []model.Proxy{p}, now.Add(time.Hour), now)
			require.ErrorIs(t, err, context.Canceled)
			_, err = st.Get(ctx, p.ID)
			require.NoError(t, err)
			removed, err = st.RetireNodes(ctx, []model.Proxy{p}, now.Add(time.Hour), now)
			require.NoError(t, err)
			require.Equal(t, []string{p.ID}, removed)
			_, err = st.Get(ctx, p.ID)
			require.ErrorIs(t, err, ErrNotFound)
			r, err := st.Retirements(ctx)
			require.NoError(t, err)
			require.True(t, now.Add(time.Hour).Equal(r[model.ConfigHashOf(p)].Until))
			var snapshot bytes.Buffer
			require.NoError(t, st.Backup(ctx, &snapshot))
			_, err = st.RetireNodes(ctx, nil, now, now.Add(2*time.Hour))
			require.NoError(t, err)
			r, err = st.Retirements(ctx)
			require.NoError(t, err)
			require.Empty(t, r)
			require.NoError(t, st.Restore(ctx, bytes.NewReader(snapshot.Bytes())))
			r, err = st.Retirements(ctx)
			require.NoError(t, err)
			require.Len(t, r, 1)
		})
	}
}
