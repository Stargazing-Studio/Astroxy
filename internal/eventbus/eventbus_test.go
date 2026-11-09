package eventbus

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestSubscribePublish verifies a subscriber receives published events.
func TestSubscribePublish(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe()
	defer cancel()

	b.Publish(LogEvent("info", "hello"))

	select {
	case ev := <-ch:
		assert.Equal(t, EventLog, ev.Type)
		assert.Equal(t, "info", ev.Level)
		assert.Equal(t, "hello", ev.Message)
		assert.False(t, ev.Timestamp.IsZero())
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}
	assert.Equal(t, int64(1), b.PublishedCount())
}

// TestMultipleSubscribers verifies fan-out to all subscribers.
func TestMultipleSubscribers(t *testing.T) {
	b := New()
	ch1, c1 := b.Subscribe()
	ch2, c2 := b.Subscribe()
	defer c1()
	defer c2()

	b.Publish(NodeEvent("n1", "node-1", "healthy", "ok"))

	for i, ch := range []<-chan Event{ch1, ch2} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d did not receive", i)
		}
	}
	assert.Equal(t, 2, b.Subscribers())
}

// TestCancelUnsubscribe verifies cancel removes the subscription and closes the channel.
func TestCancelUnsubscribe(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe()
	cancel()
	assert.Equal(t, 0, b.Subscribers())
	// Channel is closed.
	_, ok := <-ch
	assert.False(t, ok)
}

// TestEmptyEventIgnored verifies empty type events are not published.
func TestEmptyEventIgnored(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe(1)
	defer cancel()
	b.Publish(Event{})
	assert.Equal(t, int64(0), b.PublishedCount())
	select {
	case <-ch:
		t.Fatal("should not receive empty event")
	default:
	}
}

// TestBufferFullDrops verifies a full buffer drops events and increments the counter.
func TestBufferFullDrops(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe(1)
	defer cancel()
	// Fill the buffer (size 1) without draining.
	b.Publish(LogEvent("info", "a"))
	b.Publish(LogEvent("info", "b")) // dropped
	assert.Equal(t, int64(1), b.DroppedCount())
	// Drain the one buffered event so ch is consumed.
	<-ch
}

// TestClose verifies Close stops publishing and closes all subscribers.
func TestClose(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe()
	defer cancel()
	b.Close()
	b.Publish(LogEvent("info", "after close"))
	assert.Equal(t, int64(0), b.PublishedCount())
	<-ch // closed
}

// TestCloseIdempotent verifies Close is safe to call twice.
func TestCloseIdempotent(t *testing.T) {
	b := New()
	b.Close()
	b.Close()
}

func TestSubscribeAfterClose(t *testing.T) {
	b := New()
	b.Close()
	ch, cancel := b.Subscribe()
	defer cancel()
	select {
	case _, ok := <-ch:
		assert.False(t, ok)
	default:
		t.Fatal("subscription to closed bus must close immediately")
	}
	assert.Zero(t, b.Subscribers())
}

// TestEventConstructors verifies the helper constructors set the right fields.
func TestEventConstructors(t *testing.T) {
	ts := time.Now()
	tr := TrafficEvent(10, 20, ts)
	assert.Equal(t, EventTraffic, tr.Type)
	assert.Equal(t, uint64(10), tr.Upload)
	assert.Equal(t, uint64(20), tr.Download)

	cp := CheckProgress(1, 2, 1, 0, "job")
	assert.Equal(t, EventCheckProgress, cp.Type)
	assert.Equal(t, "job", cp.JobID)

	cd := CheckDone(2, 2, 2, 0, "job", 42)
	assert.Equal(t, int64(42), cd.DurationMs)

	fd := FetchDone("src", 5, "job", "boom")
	assert.Equal(t, "src", fd.Source)
	assert.Equal(t, "boom", fd.Err)

	fs := FetchStart("src", "job", 3)
	assert.Equal(t, EventFetchStart, fs.Type)
	assert.Equal(t, "src", fs.Source)
	assert.Equal(t, "job", fs.JobID)
	assert.Equal(t, 3, fs.Total)

	fe := FetchError("src", "job", "boom")
	assert.Equal(t, EventFetchError, fe.Type)
	assert.Equal(t, "src", fe.Source)
	assert.Equal(t, "boom", fe.Err)
}

// TestConcurrentPublish verifies the bus is safe under concurrent publishers.
func TestConcurrentPublish(t *testing.T) {
	b := New()
	ch, cancel := b.Subscribe(256)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				b.Publish(LogEvent("info", "x"))
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int64(1000), b.PublishedCount())
	// Drain to ensure no panic.
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}
