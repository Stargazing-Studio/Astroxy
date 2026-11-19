package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func TestCheckEventsCountOnlyCompletedNodesAndPreserveError(t *testing.T) {
	bus := eventbus.New()
	ch, cancel := bus.Subscribe(4)
	defer cancel()
	s := New(nil, nil, store.NewMemStore(), Config{}, WithEventBus(bus))
	s.publish(Event{Type: "check.progress", JobID: "job", Total: 10})
	initial := <-ch
	assert.Zero(t, initial.Unhealthy)
	s.publish(Event{Type: "check.progress", JobID: "job", Total: 10, Done: 3, Alive: 2})
	partial := <-ch
	assert.Equal(t, 1, partial.Unhealthy)
	s.publish(Event{Type: "check.done", JobID: "job", Total: 10, Done: 3, Alive: 2, Err: "disk full"})
	terminal := <-ch
	assert.Equal(t, "disk full", terminal.Err)
	assert.Equal(t, 1, terminal.Unhealthy)
	result, found := s.CheckJob("job")
	require.True(t, found)
	assert.False(t, result.Running)
	assert.Equal(t, "disk full", result.Err)
	assert.Equal(t, 3, result.Done)
	_, found = s.CheckJob("other")
	assert.False(t, found)
}

func TestCompletedCheckRemainsQueryable(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(map[bool]string{false: "batch", true: "streaming"}[streaming], func(t *testing.T) {
			st := store.NewMemStore()
			require.NoError(t, st.BulkSave(context.Background(), nodes(3)))
			var checker Checker = &fakeChecker{markAllAlive: true}
			if streaming {
				checker = &fakeProgressChecker{markAlive: true, batchSize: 2}
			}
			s := New(nil, checker, st, Config{})
			id, err := s.TriggerCheck(context.Background())
			require.NoError(t, err)
			require.Eventually(t, func() bool { return !s.IsRunning() }, time.Second, time.Millisecond)
			result, found := s.CheckJob(id)
			require.True(t, found)
			assert.Equal(t, CheckStatus{JobID: id, Done: 3, Total: 3, Healthy: 3, Persisted: 3}, result)
		})
	}
}

type waitingListStore struct {
	store.Store
	entered chan struct{}
	release chan struct{}
}

func (s *waitingListStore) List(context.Context, store.Filter) ([]model.Proxy, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-s.release
	return nil, errors.New("database unavailable")
}

func TestNewCheckDoesNotExposePreviousProgress(t *testing.T) {
	st := &waitingListStore{Store: store.NewMemStore(), entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := New(nil, &fakeChecker{}, st, Config{})
	s.resetProgress(100)
	s.setProgress(100, 75)
	id, err := s.TriggerCheck(context.Background())
	require.NoError(t, err)
	<-st.entered
	result, found := s.CheckJob(id)
	require.True(t, found)
	assert.True(t, result.Running)
	assert.Zero(t, result.Done)
	assert.Zero(t, result.Total)
	close(st.release)
	require.Eventually(t, func() bool { return !s.IsRunning() }, time.Second, time.Millisecond)
	result, found = s.CheckJob(id)
	require.True(t, found)
	assert.Equal(t, "database unavailable", result.Err)
	assert.False(t, result.Running)
}

func TestCheckProgressExcludesDeletedChangedAndSupersededResults(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	clk := newFakeClock()
	ps := nodes(5)
	for i := range ps {
		ps[i].Enabled = true
		ps[i].Alive = i != 4
		ps[i].LastCheck = time.Time{}
	}
	require.NoError(t, st.BulkSave(ctx, ps))
	c := reviewInterleavingChecker{during: func() {
		require.NoError(t, st.Delete(ctx, ps[0].ID))
		p := ps[1]
		p.Password = "changed"
		require.NoError(t, st.Save(ctx, p))
		p = ps[2]
		p.LastCheck = clk.Now().Add(time.Minute)
		require.NoError(t, st.Save(ctx, p))
	}}
	bus := eventbus.New()
	events, cancel := bus.Subscribe(10)
	defer cancel()
	s := New(nil, c, st, Config{}, WithClock(clk), WithEventBus(bus))
	require.NoError(t, s.runCheck(ctx, true))
	result, ok := s.LatestCheck()
	require.True(t, ok)
	require.Equal(t, 5, result.Done)
	require.Equal(t, 2, result.Persisted)
	require.Equal(t, 3, result.Skipped)
	require.Equal(t, 1, result.Healthy)
	require.Equal(t, 1, result.Unhealthy)
	for len(events) > 0 {
		e := <-events
		if e.Type == eventbus.EventCheckDone {
			require.Equal(t, 3, e.Skipped)
			require.Equal(t, 2, e.Persisted)
			require.Equal(t, 1, e.Unhealthy)
		}
	}
	_, err := st.Get(ctx, ps[0].ID)
	require.ErrorIs(t, err, store.ErrNotFound)
}
