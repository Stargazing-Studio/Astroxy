package subgrant

import (
	"context"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
	"time"
)

func TestGrantRotationExpiryAuditAndReferences(t *testing.T) {
	for _, backend := range []string{"memory", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			var st store.Store
			var err error
			switch backend {
			case "memory":
				st = store.NewMemStore()
			case "bbolt":
				st, err = store.OpenBoltStore(filepath.Join(t.TempDir(), "pool.db"))
			case "sqlite":
				st, err = store.OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "pool.db"))
			}
			require.NoError(t, err)
			defer st.Close()
			now := time.Now().UTC()
			svc := Service{Store: st, Now: func() time.Time { return now }}
			repo := selection.Repository{Store: st}
			group, err := repo.Save(ctx, selection.Record{Name: "Japan", Kind: "group", Spec: model.SelectionSpec{Version: 1, Countries: []string{"JP"}}}, "admin", true)
			require.NoError(t, err)
			expiry := now.Add(time.Hour)
			g, token, err := svc.Create(ctx, Grant{Name: "Team", Spec: model.SelectionSpec{Version: 1}, GroupID: group.ID, Format: "clash", Limit: 50, UpdateHours: 1, ExpiresAt: &expiry})
			require.NoError(t, err)
			require.Empty(t, g.TokenHash)
			require.NoError(t, st.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
				raw, err := tx.Get(prefix + g.ID)
				require.NoError(t, err)
				require.NotContains(t, string(raw), token)
				return nil
			}))
			_, err = svc.Authorize(ctx, g.ID, token)
			require.NoError(t, err)
			require.ErrorIs(t, repo.Delete(ctx, group.ID, "admin", true, group.Version), selection.ErrConflict)
			rotated, next, err := svc.Rotate(ctx, g.ID, g.Version, 30)
			require.NoError(t, err)
			_, err = svc.Authorize(ctx, g.ID, token)
			require.NoError(t, err)
			_, err = svc.Authorize(ctx, g.ID, next)
			require.NoError(t, err)
			_, _, err = svc.Rotate(ctx, g.ID, g.Version, 0)
			require.ErrorIs(t, err, ErrConflict)
			now = now.Add(time.Minute)
			_, err = svc.Authorize(ctx, g.ID, token)
			require.ErrorIs(t, err, ErrUnauthorized)
			revision, err := store.RecordRevision(ctx, st)
			require.NoError(t, err)
			for range 102 {
				require.NoError(t, svc.Record(ctx, g.ID, Audit{IP: "192.0.2.1", UserAgent: "client", Nodes: 4, Status: 200}))
			}
			audit, err := svc.Audit(ctx, g.ID)
			require.NoError(t, err)
			require.Len(t, audit, 100)
			after, err := store.RecordRevision(ctx, st)
			require.NoError(t, err)
			require.Equal(t, revision, after, "access logs do not invalidate group results")
			rows, err := svc.List(ctx)
			require.NoError(t, err)
			raw, _ := json.Marshal(rows)
			require.NotContains(t, string(raw), digest(next))
			require.NoError(t, svc.Revoke(ctx, g.ID, rotated.Version))
			_, err = svc.Authorize(ctx, g.ID, next)
			require.ErrorIs(t, err, ErrUnauthorized)
			require.NoError(t, repo.Delete(ctx, group.ID, "admin", true, group.Version))
		})
	}
}
