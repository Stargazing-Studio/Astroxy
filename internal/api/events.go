package api

import (
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
)

// eventRecord is a structured recent-event record surfaced via /api/events.
// It mirrors the frontend HealthEvent shape (web/lib/types.ts): id, type,
// nodeName, message, timestamp.
type eventRecord struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	NodeID    string    `json:"nodeId,omitempty"`
	NodeName  string    `json:"nodeName,omitempty"`
	Source    string    `json:"source,omitempty"`
	Message   string    `json:"message,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// eventRing is a fixed-capacity ring buffer of recent event records, kept in
// insertion order (newest last). It subscribes to the eventbus and translates
// each bus event into a record so /api/events reflects real fetch/check/node
// activity instead of an always-empty array.
type eventRing struct {
	mu    sync.Mutex
	cap   int
	recs  []eventRecord
	seq   int64
}

// newEventRing builds a ring with the given capacity.
func newEventRing(capacity int) *eventRing {
	if capacity <= 0 {
		capacity = 200
	}
	return &eventRing{cap: capacity, recs: make([]eventRecord, 0, capacity)}
}

// add appends a record, evicting the oldest when full. It assigns a stable
// unique id derived from the ring's monotonic sequence.
func (r *eventRing) add(rec eventRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	rec.ID = itoaN64(r.seq)
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now()
	}
	if len(r.recs) >= r.cap {
		r.recs = r.recs[1:]
	}
	r.recs = append(r.recs, rec)
}

// list returns the most recent n records (newest last). n<=0 returns all.
func (r *eventRing) list(n int) []eventRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n <= 0 || n > len(r.recs) {
		n = len(r.recs)
	}
	out := make([]eventRecord, n)
	copy(out, r.recs[len(r.recs)-n:])
	return out
}

// subscribe wires the ring to the eventbus, translating relevant events into
// records. It runs a goroutine that exits when the bus channel is closed.
func (r *eventRing) subscribe(bus *eventbus.Bus) {
	ch, cancel := bus.Subscribe(256)
	go func() {
		defer cancel()
		for ev := range ch {
			if rec, ok := translateEvent(ev); ok {
				r.add(rec)
			}
		}
	}()
}

// translateEvent maps a bus Event to an eventRecord. Node events carry the
// per-node fields directly; check/fetch events are summarized as pool-level
// messages with the job/source as the "node" label. ok=false for ignored
// event types (e.g. logs, traffic) that don't belong in the events feed.
func translateEvent(ev eventbus.Event) (eventRecord, bool) {
	switch ev.Type {
	case eventbus.EventNode:
		typ := ev.Status
		if typ == "" {
			typ = "unhealthy"
		}
		return eventRecord{
			Type:      typ,
			NodeID:    ev.NodeID,
			NodeName:  ev.NodeName,
			Message:   ev.Message,
			Timestamp: ev.Timestamp,
		}, true
	case eventbus.EventCheckDone:
		msg := ev.Message
		if msg == "" {
			msg = "health check completed"
		}
		return eventRecord{
			Type:      "healthy",
			NodeName:  "Pool",
			Message:   msg,
			Timestamp: ev.Timestamp,
		}, true
	case eventbus.EventFetchDone:
		msg := ev.Message
		if msg == "" {
			if ev.Err != "" {
				msg = "source refresh failed: " + ev.Err
			} else {
				msg = "source refresh completed"
			}
		}
		typ := "healthy"
		if ev.Err != "" {
			typ = "unhealthy"
		}
		return eventRecord{
			Type:      typ,
			Source:    ev.Source,
			NodeName:  ev.Source,
			Message:   msg,
			Timestamp: ev.Timestamp,
		}, true
	case eventbus.EventFetchError:
		// A fetch.error is published when the aggregate FetchAll itself fails
		// (all sources errored / no fetcher), as opposed to EventFetchDone with
		// a per-source ev.Err. Surface it as a pool-level error so the dashboard
		// events feed reflects the outage. Source is preserved when set so the
		// operator can attribute it; the message comes from ev.Err (or ev.Message
		// when the publisher already formatted one).
		msg := ev.Message
		if msg == "" {
			if ev.Err != "" {
				msg = "fetch failed: " + ev.Err
			} else {
				msg = "fetch failed"
			}
		}
		return eventRecord{
			Type:      "error",
			Source:    ev.Source,
			NodeName:  ev.Source,
			Message:   msg,
			Timestamp: ev.Timestamp,
		}, true
	}
	return eventRecord{}, false
}

// itoaN64 is a tiny int64 -> string helper for record ids.
func itoaN64(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// toHealthEventDTO converts a stored event record to the API DTO the frontend
// HealthEvent type expects (web/lib/types.ts): id, type, nodeName, message,
// timestamp (RFC3339).
func toHealthEventDTO(r eventRecord) healthEventDTO {
	return healthEventDTO{
		ID:        r.ID,
		NodeID:    r.NodeID,
		NodeName:  r.NodeName,
		Type:      r.Type,
		Message:   r.Message,
		Timestamp: r.Timestamp.UTC().Format(time.RFC3339),
	}
}
