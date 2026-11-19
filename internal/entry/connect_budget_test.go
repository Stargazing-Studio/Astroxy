package entry

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

type deadlineDial struct{ calls atomic.Int32 }

func (d *deadlineDial) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	d.calls.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRetriesShareConnectionBudget(t *testing.T) {
	dial := &deadlineDial{}
	svc := New(Config{MaxRetries: 2, HandshakeTimeout: 120 * time.Millisecond}, &stubSource{nodes: []model.Proxy{
		{ID: "a", Host: "a.test", Port: 80, Scheme: "http"},
		{ID: "b", Host: "b.test", Port: 80, Scheme: "http"},
		{ID: "c", Host: "c.test", Port: 80, Scheme: "http"},
	}}, WithDialer(dial))
	started := time.Now()
	svc.handleConnection(context.Background(), &fakeConn{}, "target.test:443", "", nil)
	require.Equal(t, int32(1), dial.calls.Load(), "the first timeout consumed the shared budget")
	require.Less(t, time.Since(started), 300*time.Millisecond)
}
