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
			assert.Equal(t, CheckStatus{JobID: id, Done: 3, Total: 3, Healthy: 3}, result)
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
