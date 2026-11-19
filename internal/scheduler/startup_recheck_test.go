package scheduler

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

type startupFetcher struct {
	started chan struct{}
	release chan struct{}
}

func (f *startupFetcher) FetchAll(ctx context.Context) ([]model.RawProxy, error) {
	close(f.started)
	select {
	case <-f.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []model.RawProxy{{Host: "new", Port: 80, Scheme: "http"}}, nil
}

func TestStartupRechecksStoredNodesBeforeSlowFetch(t *testing.T) {
	st := store.NewMemStore()
	p := model.Proxy{ID: model.ProxyID("existing", 80, "http"), Host: "existing", Port: 80, Scheme: "http", Enabled: true, NextCheckAt: time.Now().Add(24 * time.Hour)}
	require.NoError(t, st.Save(context.Background(), p))
	f := &startupFetcher{started: make(chan struct{}), release: make(chan struct{})}
	s := New(f, &fakeChecker{markAllAlive: true}, st, Config{RefreshOnStartup: true, FetchInterval: time.Hour, CheckInterval: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Start(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-f.started:
	case <-time.After(2 * time.Second):
		t.Fatal("startup fetch did not begin")
	}
	got, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.True(t, got.Alive, "persisted node must be checked before slow sources finish")
	require.Equal(t, 1, got.SuccessCount)
	close(f.release)
	require.Eventually(t, func() bool { p, err := st.Get(ctx, model.ProxyID("new", 80, "http")); return err == nil && p.Alive }, time.Second, 5*time.Millisecond)
	got, err = st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, 1, got.SuccessCount, "freshly checked nodes must not be probed twice")
}
