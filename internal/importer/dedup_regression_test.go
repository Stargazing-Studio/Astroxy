package importer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

type unreadableNodes struct{ store.Store }

func (s unreadableNodes) Get(context.Context, string) (model.Proxy, error) {
	return model.Proxy{}, errors.New("database unavailable")
}

func TestImportDoesNotOverwriteWhenExistingStateCannotBeRead(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	p := Parse("http://user:secret@proxy.example:8080", FormatRaw).Valid[0]
	p.Enabled = false
	p.Name = "keep me"
	require.NoError(t, st.Save(ctx, p))
	_, err := Import(ctx, unreadableNodes{st}, "http://user:secret@proxy.example:8080", FormatRaw, "manual")
	require.Error(t, err)
	got, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, p, got)
}

func TestImportAdoptsLegacyAndKeepsDifferentCredentials(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	input := "http://user:secret@proxy.example:8080"
	p := Parse(input, FormatRaw).Valid[0]
	p.ID = model.LegacyProxyID(p)
	p.Name = "preserved"
	p.Enabled = false
	p.LastCheck = time.Now()
	p.ProbeFailureSince = p.LastCheck.Add(-time.Hour)
	require.NoError(t, st.Save(ctx, p))
	for i := 0; i < 2; i++ {
		_, err := Import(ctx, st, input+"\n"+input+"\nhttp://user:other@proxy.example:8080", FormatRaw, "my imports")
		require.NoError(t, err)
	}
	nodes, err := st.List(ctx, store.Filter{})
	require.NoError(t, err)
	require.Len(t, nodes, 2)
	got, err := st.Get(ctx, model.ProxyIdentity(p))
	require.NoError(t, err)
	require.False(t, got.Enabled)
	require.True(t, got.UserManaged)
	require.Equal(t, p.Name, got.Name)
	require.Equal(t, p.ProbeFailureSince, got.ProbeFailureSince)
}
