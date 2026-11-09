package store

import (
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/stretchr/testify/require"
)

func TestSessionOriginSurvivesRestart(t *testing.T) {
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
			a := auth.New("test-bootstrap", auth.WithTokenStore(ts))
			bootstrap, _, err := a.Login("test-bootstrap", false, "test-client")
			require.NoError(t, err)
			managed, _ := a.IssueSession("admin", "admin", false)
			require.NoError(t, ts.Save("legacy", time.Now().Add(time.Hour)))
			closeStore()
			if backend == "bbolt" {
				ts = openBoltTokenStoreAt(t, path)
			} else {
				ts = openSQLTokenStoreAt(t, path)
			}
			a = auth.New("test-bootstrap", auth.WithTokenStore(ts))
			info, ok := a.SessionFor(bootstrap)
			require.True(t, ok)
			require.True(t, info.Bootstrap)
			require.Equal(t, "admin", info.Username)
			info, ok = a.SessionFor(managed)
			require.True(t, ok)
			require.False(t, info.Bootstrap)
			require.Equal(t, "admin", info.Username)
			info, ok = a.SessionFor("legacy")
			require.True(t, ok)
			require.Empty(t, info.Username)
			require.Empty(t, info.Role)
		})
	}
}
