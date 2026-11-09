package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

type bulkProbeDialer struct {
	delay  time.Duration
	active atomic.Int32
	max    atomic.Int32
	calls  atomic.Int32
}

type bulkDialFunc func(context.Context, string) (net.Conn, error)

func (f bulkDialFunc) DialContext(ctx context.Context, _, address string, _ time.Duration) (net.Conn, error) {
	return f(ctx, address)
}

func TestBulkProbeKeepsEditsAndDoesNotResurrectDeletedNodes(t *testing.T) {
	s, st, body := bulkProbeFixture(t, 3, &bulkProbeDialer{})
	started, release := make(chan struct{}, 3), make(chan struct{})
	s.checker = checker.New(3, 1, "https://example.test", 0, checker.WithDialer(bulkDialFunc(func(ctx context.Context, _ string) (net.Conn, error) {
		started <- struct{}{}
		select {
		case <-release:
			return nil, errors.New("unreachable")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})))
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.handleNodesBulk(w, httptest.NewRequest("POST", "/api/nodes/bulk", strings.NewReader(body)))
	}()
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("probe did not start")
		}
	}
	ctx := context.Background()
	s.nodeWriteGuard.Lock()
	p, err := st.Get(ctx, "node-0")
	require.NoError(t, err)
	p.Enabled = false
	p.Status = model.StatusDisabled
	require.NoError(t, st.Save(ctx, p))
	require.NoError(t, st.Delete(ctx, "node-1"))
	p, err = st.Get(ctx, "node-2")
	require.NoError(t, err)
	p.Host = "changed.test"
	require.NoError(t, st.Save(ctx, p))
	s.nodeWriteGuard.Unlock()
	close(release)
	<-done
	var result struct {
		Affected int                 `json:"affected"`
		Errors   []map[string]string `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, 1, result.Affected)
	require.Len(t, result.Errors, 2)
	require.Equal(t, "node-1", result.Errors[0]["id"])
	require.Equal(t, "node-2", result.Errors[1]["id"])
	p, err = st.Get(ctx, "node-0")
	require.NoError(t, err)
	require.False(t, p.Enabled)
	require.Equal(t, model.StatusDisabled, p.Status)
	_, err = st.Get(ctx, "node-1")
	require.ErrorIs(t, err, store.ErrNotFound)
	p, err = st.Get(ctx, "node-2")
	require.NoError(t, err)
	require.Zero(t, p.FailureCount)
}

func TestBulkProbeCancellationKeepsCompletedWrites(t *testing.T) {
	s, st, body := bulkProbeFixture(t, 2, &bulkProbeDialer{})
	p, err := st.Get(context.Background(), "node-0")
	require.NoError(t, err)
	p.Host = "fast.test"
	require.NoError(t, st.Save(context.Background(), p))
	s.checker = checker.New(2, 2, "https://example.test", 0, checker.WithDialer(bulkDialFunc(func(ctx context.Context, address string) (net.Conn, error) {
		if strings.HasPrefix(address, "fast.test:") {
			return nil, errors.New("unreachable")
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.handleNodesBulk(w, httptest.NewRequest("POST", "/api/nodes/bulk", strings.NewReader(body)).WithContext(ctx))
	}()
	require.Eventually(t, func() bool { p, _ := st.Get(context.Background(), "node-0"); return !p.LastCheck.IsZero() }, time.Second, 5*time.Millisecond)
	cancel()
	<-done
	var result struct {
		Affected int                 `json:"affected"`
		Errors   []map[string]string `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, 1, result.Affected)
	require.Len(t, result.Errors, 1)
	require.Equal(t, "node-1", result.Errors[0]["id"])
	p, err = st.Get(context.Background(), "node-1")
	require.NoError(t, err)
	require.True(t, p.LastCheck.IsZero())
	require.Zero(t, p.FailureCount)
}

func (d *bulkProbeDialer) DialContext(ctx context.Context, _, _ string, _ time.Duration) (net.Conn, error) {
	d.calls.Add(1)
	n := d.active.Add(1)
	defer d.active.Add(-1)
	for old := d.max.Load(); n > old; old = d.max.Load() {
		if d.max.CompareAndSwap(old, n) {
			break
		}
	}
	select {
	case <-time.After(d.delay):
		return nil, errors.New("simulated unreachable node")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func bulkProbeFixture(t testing.TB, count int, d *bulkProbeDialer) (*Server, store.Store, string) {
	t.Helper()
	st := store.NewMemStore()
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("node-%d", i)
		if err := st.Save(context.Background(), model.Proxy{ID: ids[i], Host: "example.test", Port: 8080, Scheme: model.SchemeHTTP, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	s := New(st, nil, &config.Config{}, "", WithChecker(checker.New(4, 1, "https://example.test/generate_204", 0, checker.WithDialer(d))))
	body, err := json.Marshal(map[string]any{"ids": ids, "action": "probe"})
	if err != nil {
		t.Fatal(err)
	}
	return s, st, string(body)
}

func TestBulkProbeUsesSharedWorkersAndReportsEachUniqueNode(t *testing.T) {
	d := &bulkProbeDialer{delay: 15 * time.Millisecond}
	s, st, _ := bulkProbeFixture(t, 8, d)
	body := `{"ids":["node-0","node-1","node-2","node-3","node-4","node-5","node-6","node-7","node-0","missing"],"action":"probe"}`
	w := httptest.NewRecorder()
	s.handleNodesBulk(w, httptest.NewRequest(http.MethodPost, "/api/nodes/bulk", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Greater(t, d.max.Load(), int32(1))
	require.LessOrEqual(t, d.max.Load(), int32(4))
	require.EqualValues(t, 8, d.calls.Load())
	var result struct {
		Affected int                 `json:"affected"`
		Errors   []map[string]string `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, 8, result.Affected)
	require.Len(t, result.Errors, 1)
	require.Equal(t, "missing", result.Errors[0]["id"])
	p, err := st.Get(context.Background(), "node-0")
	require.NoError(t, err)
	require.Equal(t, 1, p.FailureCount)
}

func BenchmarkBulkProbe(b *testing.B) {
	s, _, body := bulkProbeFixture(b, 40, &bulkProbeDialer{delay: 5 * time.Millisecond})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		s.handleNodesBulk(w, httptest.NewRequest(http.MethodPost, "/api/nodes/bulk", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			b.Fatal(w.Body.String())
		}
	}
}
