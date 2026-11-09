package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/stretchr/testify/require"
)

func TestAtomicUserChangeAcrossStores(t *testing.T) {
	for _, backend := range []string{"mem", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st Store
			var err error
			switch backend {
			case "mem":
				st = NewMemStore()
			case "bbolt":
				st, err = OpenBoltStore(filepath.Join(t.TempDir(), "users.db"))
			case "sqlite":
				st, err = OpenSQLStore("sqlite", sqliteTempDSN(t))
			}
			require.NoError(t, err)
			defer st.Close()
			ctx := context.Background()
			u, err := st.ChangeUser(ctx, "owner", func(current *User) (*User, error) {
				require.Nil(t, current)
				return &User{ID: "owner", Username: "owner", Role: RoleAdmin, PasswordHash: "old", BackupCodes: []string{"backup"}}, nil
			})
			require.NoError(t, err)
			require.NotEmpty(t, u.SessionVersion)
			originalVersion := u.SessionVersion
			failure := errors.New("cancel this update")
			_, err = st.ChangeUser(ctx, u.ID, func(current *User) (*User, error) {
				current.BackupCodes[0] = "mutated"
				current.PasswordHash = "changed"
				return current, failure
			})
			require.ErrorIs(t, err, failure)
			stored, err := st.GetUser(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, []string{"backup"}, stored.BackupCodes)
			require.Equal(t, "old", stored.PasswordHash)
			for _, change := range []func(*User) (*User, error){
				func(u *User) (*User, error) { u.Role = RoleViewer; return u, nil },
				func(u *User) (*User, error) { u.Disabled = true; return u, nil },
				func(*User) (*User, error) { return nil, nil },
			} {
				_, err = st.ChangeUser(ctx, u.ID, change)
				require.ErrorIs(t, err, ErrLastAdmin)
			}
			_, err = st.ChangeUser(ctx, u.ID, func(u *User) (*User, error) { u.Username = "renamed"; return u, nil })
			require.ErrorIs(t, err, ErrUserIdentityChanged)
			u, err = st.ChangeUser(ctx, u.ID, func(u *User) (*User, error) { u.PasswordHash = "new"; return u, nil })
			require.NoError(t, err)
			require.NotEqual(t, originalVersion, u.SessionVersion)
			resetVersion := u.SessionVersion
			u, err = st.ChangeUser(ctx, u.ID, func(u *User) (*User, error) { u.TotpSecret = "setup"; u.TotpEnabled = true; return u, nil })
			require.NoError(t, err)
			require.Equal(t, resetVersion, u.SessionVersion, "enrollment preserves signed-in administrator while backup codes are shown")
			u.BackupCodes[0] = "caller mutation"
			stored, err = st.GetUser(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, []string{"backup"}, stored.BackupCodes)
			stored.BackupCodes[0] = "read mutation"
			again, err := st.GetUser(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, []string{"backup"}, again.BackupCodes)
			_, err = st.ChangeUser(ctx, u.ID, func(u *User) (*User, error) { u.TotpEnabled = false; return u, nil })
			require.NoError(t, err)
			stored, err = st.GetUser(ctx, u.ID)
			require.NoError(t, err)
			require.NotEqual(t, resetVersion, stored.SessionVersion)
		})
	}
}

func TestSessionVersionPersistsAndOldVersionRevocationPreservesNewLogin(t *testing.T) {
	for _, backend := range []string{"bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var ts auth.TokenStore
			var path string
			var closeStore func()
			if backend == "bbolt" {
				ts, path, closeStore = newBoltTokenStore(t)
			} else {
				ts, path, closeStore = newSQLTokenStore(t)
			}
			for _, version := range []string{"old", "new", ""} {
				require.NoError(t, ts.(auth.SessionStore).SaveSession("token-"+version, auth.SessionInfo{Username: "alice", Role: "operator", UserVersion: version, Expiry: time.Now().Add(time.Hour)}))
			}
			require.NoError(t, ts.(auth.SessionVersionStore).DeleteSessionsByVersion("alice", "old"))
			closeStore()
			if backend == "bbolt" {
				ts = openBoltTokenStoreAt(t, path)
			} else {
				ts = openSQLTokenStoreAt(t, path)
			}
			_, ok := ts.(auth.SessionStore).LookupSession("token-old")
			require.False(t, ok)
			fresh, ok := ts.(auth.SessionStore).LookupSession("token-new")
			require.True(t, ok)
			require.Equal(t, "new", fresh.UserVersion)
			legacy, ok := ts.(auth.SessionStore).LookupSession("token-")
			require.True(t, ok)
			require.Empty(t, legacy.UserVersion)
		})
	}
}
