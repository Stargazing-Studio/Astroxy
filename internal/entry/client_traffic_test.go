package entry

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
	"github.com/stretchr/testify/require"
)

func TestPipeEnforcesClientQuotaAndSettlesActualBytes(t *testing.T) {
	quota := uint64(40)
	policy := &config.ClientPolicy{Selection: model.SelectionSpec{Version: 1}, QuotaBytes: &quota, PeriodStart: time.Now()}
	ledger := &usage.Ledger{Store: store.NewMemStore()}
	svc := New(Config{APIKeys: []APIKey{{ID: "a", Name: "alice", Key: "key", Policy: policy}}}, nil, WithUsage(ledger))
	ctx, release, err := svc.authorizeClient(context.Background(), "alice", "target.example:443")
	require.NoError(t, err)
	app, in := net.Pipe()
	up, target := net.Pipe()
	defer app.Close()
	defer target.Close()
	done := make(chan struct{})
	go func() { defer close(done); defer release(); _, _, _ = pipeContext(ctx, in, up, time.Second) }()
	written := make(chan int, 1)
	go func() { n, _ := app.Write(make([]byte, 100)); written <- n; app.Close() }()
	data, err := io.ReadAll(target)
	require.NoError(t, err)
	require.Len(t, data, 40)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("quota tunnel did not stop")
	}
	account, err := ledger.Read(context.Background(), "a", policy)
	require.NoError(t, err)
	require.EqualValues(t, 40, account.Upload)
	require.Zero(t, account.Reserved)
	require.Empty(t, svc.clients.active)
	_, _, err = svc.authorizeClient(context.Background(), "alice", "target.example:443")
	require.ErrorIs(t, err, ErrClientPolicy)
}
