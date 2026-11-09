package geo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCountryWaiterCanCancelWithoutInterruptingLeader(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte(`{"countryCode":"us","country":"United States","status":"success"}`))
	}))
	defer srv.Close()
	defer releaseOnce.Do(func() { close(release) })
	hr := NewHTTPResolver(srv.URL+"/%s", WithResolverClient(srv.Client())).(*httpResolver)
	leader := make(chan error, 1)
	go func() {
		_, _, err := hr.Country(context.Background(), "203.0.113.1")
		leader <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("leader lookup did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	follower := make(chan error, 1)
	go func() {
		_, _, err := hr.Country(ctx, "203.0.113.1")
		follower <- err
	}()
	require.Eventually(t, func() bool {
		hr.ifMu.Lock()
		defer hr.ifMu.Unlock()
		return hr.inflight["203.0.113.1"].refs == 2
	}, time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-follower:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("canceled lookup remained blocked behind the leader")
	}
	assert.Equal(t, int64(1), calls.Load())
	select {
	case <-leader:
		t.Fatal("canceling a waiter interrupted its leader")
	default:
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-leader:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("leader did not finish")
	}
	hr.ifMu.Lock()
	assert.Empty(t, hr.inflight)
	hr.ifMu.Unlock()
	code, _, err := hr.Country(context.Background(), "203.0.113.1")
	require.NoError(t, err)
	assert.Equal(t, "US", code)
	assert.Equal(t, int64(1), calls.Load())
}
