// Package eventbus is a typed in-memory pub/sub bus used to fan runtime events
// out to WebSocket clients. Producers (scheduler, checker, entry listener,
// metrics, log buffer) publish typed Event values; the API WebSocket layer
// subscribes and forwards JSON to connected clients.
//
// The bus is safe for concurrent use. Subscriptions are buffered channels; a
// slow consumer does not block the publisher (events are dropped on a full
// buffer, matching the best-effort progress semantics). The package is
// intentionally small and dependency-free so it can be reused by tests.
package eventbus

import (
	"sync"
	"sync/atomic"
	"time"
)

// EventType identifies a kind of bus event. It matches the `type` field in the
// WS JSON contract (API_CONTRACT.md §6).
type EventType string

// Event types published on the bus.
const (
	EventLog           EventType = "log"            // { level, message, timestamp }
	EventTraffic       EventType = "traffic"        // { upload, download, ts }
	EventNode          EventType = "node.event"     // { nodeId, nodeName, status, message, timestamp }
	EventCheckProgress EventType = "check.progress" // { done, total, healthy, unhealthy, job_id }
	EventCheckDone     EventType = "check.done"     // { done, total, healthy, unhealthy, job_id, duration_ms }
	EventFetchStart    EventType = "fetch.start"    // { source?, count?, job_id?, total }
	EventFetchDone     EventType = "fetch.done"     // { source, count, job_id, err? }
	EventFetchError    EventType = "fetch.error"    // { source, job_id, err }
)

// Event is a bus message. The Type field selects which other fields are
// meaningful; zero values are omitted by the JSON encoder in the WS layer.
type Event struct {
	Type      EventType `json:"type"`
	Timestamp time.Time `json:"timestamp,omitempty"`

	// Log fields.
	Level   string `json:"level,omitempty"`
	Message string `json:"message,omitempty"`

	// Traffic fields.
	Upload               uint64    `json:"upload,omitempty"`
	Download             uint64    `json:"download,omitempty"`
	TS                   time.Time `json:"ts,omitempty"`
	CurrentUploadSpeed   *float64  `json:"currentUploadSpeed,omitempty"`
	CurrentDownloadSpeed *float64  `json:"currentDownloadSpeed,omitempty"`

	// Node event fields.
	NodeID   string `json:"nodeId,omitempty"`
	NodeName string `json:"nodeName,omitempty"`
	Status   string `json:"status,omitempty"`

	// Check / fetch fields.
	Skipped    int    `json:"skipped,omitempty"`
	Persisted  int    `json:"persisted,omitempty"`
	Done       int    `json:"done,omitempty"`
	Total      int    `json:"total,omitempty"`
	Healthy    int    `json:"healthy,omitempty"`
	Unhealthy  int    `json:"unhealthy,omitempty"`
	JobID      string `json:"job_id,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Source     string `json:"source,omitempty"`
	SourceID   string `json:"sourceId,omitempty"`
	Count      int    `json:"count,omitempty"`
	Err        string `json:"err,omitempty"`
}

// Bus is the in-memory pub/sub. Construct with New.
type Bus struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}

	// counters for observability / tests.
	published atomic.Int64
	dropped   atomic.Int64
	closed    atomic.Bool
}

// New creates an empty bus.
func New() *Bus { return &Bus{subs: make(map[chan Event]struct{})} }

// Publish fans evt out to every subscriber. A nil/empty event is ignored. The
// Timestamp is set to now when unset. A full subscriber buffer causes the event
// to be dropped (best-effort) and the dropped counter incremented.
func (b *Bus) Publish(evt Event) {
	if evt.Type == "" {
		return
	}
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now()
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	// Re-check closed inside the RLock. Close needs the write lock to close
	// channels, so while we hold the RLock no channel in b.subs can be closed
	// underneath us. The pre-lock check alone left a window where Close could
	// run between the check and RLock acquisition.
	if b.closed.Load() {
		return
	}
	b.published.Add(1)
	for ch := range b.subs {
		select {
		case ch <- evt:
		default:
			b.dropped.Add(1)
		}
	}
}

// Subscribe returns a buffered channel receiving events plus a cancel func to
// release the subscription. The buffer size is bufferSize when > 0, else 32.
func (b *Bus) Subscribe(bufferSize ...int) (<-chan Event, func()) {
	size := 32
	if len(bufferSize) > 0 && bufferSize[0] > 0 {
		size = bufferSize[0]
	}
	ch := make(chan Event, size)
	b.mu.Lock()
	if b.closed.Load() {
		close(ch)
	} else {
		b.subs[ch] = struct{}{}
	}
	b.mu.Unlock()
	return ch, func() { b.unsubscribe(ch) }
}

// unsubscribe removes and closes the channel. Safe to call multiple times.
func (b *Bus) unsubscribe(ch chan Event) {
	b.mu.Lock()
	if _, ok := b.subs[ch]; ok {
		delete(b.subs, ch)
		close(ch)
	}
	b.mu.Unlock()
}

// Close shuts down the bus, closing all subscriptions and rejecting further
// publishes.
func (b *Bus) Close() {
	if !b.closed.CompareAndSwap(false, true) {
		return
	}
	b.mu.Lock()
	for ch := range b.subs {
		delete(b.subs, ch)
		close(ch)
	}
	b.mu.Unlock()
}

// Subscribers returns the current subscriber count (mainly for tests).
func (b *Bus) Subscribers() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

// PublishedCount returns the total events published (tests/observability).
func (b *Bus) PublishedCount() int64 { return b.published.Load() }

// DroppedCount returns the total events dropped due to full buffers.
func (b *Bus) DroppedCount() int64 { return b.dropped.Load() }

// LogEvent builds a log Event from level + message.
func LogEvent(level, message string) Event {
	return Event{Type: EventLog, Level: level, Message: message, Timestamp: time.Now()}
}

// NodeEvent constructs a node lifecycle event.
func NodeEvent(nodeID, nodeName, status, message string) Event {
	return Event{
		Type:      EventNode,
		NodeID:    nodeID,
		NodeName:  nodeName,
		Status:    status,
		Message:   message,
		Timestamp: time.Now(),
	}
}

// TrafficEvent constructs a periodic traffic sample.
func TrafficEvent(upload, download uint64, ts time.Time) Event {
	return Event{Type: EventTraffic, Upload: upload, Download: download, TS: ts, Timestamp: time.Now()}
}

// CheckProgress constructs a check.progress event.
func CheckProgress(done, total, healthy, unhealthy int, jobID string) Event {
	return Event{Type: EventCheckProgress, Done: done, Total: total, Healthy: healthy, Unhealthy: unhealthy, JobID: jobID, Timestamp: time.Now()}
}

// CheckDone constructs a check.done event.
func CheckDone(done, total, healthy, unhealthy int, jobID string, durationMs int64) Event {
	return Event{Type: EventCheckDone, Done: done, Total: total, Healthy: healthy, Unhealthy: unhealthy, JobID: jobID, DurationMs: durationMs, Timestamp: time.Now()}
}

// FetchDone constructs a fetch.done event.
func FetchDone(source string, count int, jobID string, errMsg string) Event {
	e := Event{Type: EventFetchDone, Source: source, Count: count, JobID: jobID, Timestamp: time.Now()}
	if errMsg != "" {
		e.Err = errMsg
	}
	return e
}

// FetchStart constructs a fetch.start event. source is empty for the aggregate
// "all sources started" event and set for the per-source start. total is the
// number of sources being refreshed (aggregate) or 0 (per-source).
func FetchStart(source string, jobID string, total int) Event {
	return Event{Type: EventFetchStart, Source: source, JobID: jobID, Total: total, Timestamp: time.Now()}
}

// FetchError constructs a fetch.error event for a per-source refresh failure.
// The source name is preserved so the frontend source-card can attribute the
// failure and show its error toast + stop the refresh animation.
func FetchError(source string, jobID string, errMsg string) Event {
	return Event{Type: EventFetchError, Source: source, JobID: jobID, Err: errMsg, Timestamp: time.Now()}
}
