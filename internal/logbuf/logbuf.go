// Package logbuf is a fixed-capacity ring buffer of recent log entries surfaced
// through /api/logs (API_CONTRACT.md §7). Append adds entries; List returns
// up to `limit` entries, optionally filtered by level and a case-insensitive
// substring search.
//
// The buffer is safe for concurrent use. When full, the oldest entry is
// dropped on the next Append.
package logbuf

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultCapacity is the contract-suggested ring size.
const DefaultCapacity = 1000

// persistQueueCapacity bounds the background durability queue. When full,
// Append drops new entries rather than blocking the hot audit path — the
// in-memory ring stays the source of truth, so a dropped entry only leaves
// the durable copy stale.
const persistQueueCapacity = 1024

// Entry is a single log line kept by the buffer.
type Entry struct {
	Profile      string    `json:"profile,omitempty"`
	ProxyID      string    `json:"proxy_id,omitempty"`
	ClientID     string    `json:"client_id,omitempty"`
	Target       string    `json:"target,omitempty"`
	Stage        string    `json:"stage,omitempty"`
	ConnectionID string    `json:"connection_id,omitempty"`
	ID           int64     `json:"id"`
	Time         time.Time `json:"time"`
	Level        string    `json:"level"`
	Message      string    `json:"message"`
	// Actor is the authenticated principal that produced this log line, used
	// for audit entries ("admin" for session auth, "key:<name>" for API keys).
	// Empty for system/runtime logs (scheduler, entry listener, main).
	Actor string `json:"actor,omitempty"`
	// IP is the client IP captured for audit entries. Empty for system logs.
	IP string `json:"ip,omitempty"`
}

// Buffer is the ring buffer.
type Buffer struct {
	mu       sync.Mutex
	entries  []Entry
	capacity int
	head     int // index of the oldest entry
	count    int // number of entries currently stored
	nextID   atomic.Int64

	// --- optional durable persistence (C6) ---------------------------------
	// persist is the on-disk persistence hook. When nil (the default) the
	// buffer is a pure in-memory ring and Append/AppendWith are the only
	// writes. When set via WithPersister, every appended entry is also
	// dispatched to a bounded background queue and written by a single
	// drain goroutine — best-effort, non-blocking, so a slow or failing
	// sink never stalls the hot audit path or the in-memory ring.
	persist      func(Entry) error
	persistQueue chan Entry
	persistStop  chan struct{}
	persistDone  chan struct{}
	closeOnce    sync.Once
	dropped      atomic.Uint64
}

// New creates a buffer with the given capacity. A capacity <= 0 uses the
// default.
func New(capacity int) *Buffer {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	return &Buffer{capacity: capacity, entries: make([]Entry, capacity)}
}

// Option configures a Buffer.
type Option func(*Buffer)

// NewWithPersister is the convenience constructor used by callers (e.g. main)
// that want a buffer plus a persister attached in one call. It is equivalent
// to New(capacity) followed by WithPersister(fn)(&b). A nil fn yields a pure
// in-memory ring (the persister goroutine is never started).
func NewWithPersister(capacity int, fn func(Entry) error) *Buffer {
	b := New(capacity)
	if fn != nil {
		WithPersister(fn)(b)
	}
	return b
}

// WithPersister attaches an asynchronous, bounded durability hook to the
// buffer. Every Append/AppendWith dispatches the entry to a background
// goroutine that calls fn(entry); if the bounded queue is full the entry is
// dropped rather than blocking the caller — the in-memory ring stays the
// source of truth for /api/logs and the on-disk copy is durable best-effort.
// A nil fn is a no-op. The drain goroutine runs until Close is called (or the
// process exits). Use this to append audit entries to a rolling JSONL file
// or a bbolt "audit" bucket so they survive restarts.
func WithPersister(fn func(Entry) error) Option {
	return func(b *Buffer) {
		if fn == nil {
			return
		}
		b.persist = fn
		b.persistQueue = make(chan Entry, persistQueueCapacity)
		b.persistStop = make(chan struct{})
		b.persistDone = make(chan struct{})
		go b.drainPersist()
	}
}

// drainPersist runs in a background goroutine started by WithPersister. It
// writes each queued entry via persist until Close signals stop, then exits.
// A persist error is ignored (best-effort); the in-memory ring already holds
// the entry for /api/logs, so a disk-write failure does not lose it from the
// live view — only from the durable copy.
func (b *Buffer) drainPersist() {
	defer close(b.persistDone)
	for {
		select {
		case <-b.persistStop:
			return
		case e := <-b.persistQueue:
			_ = b.persist(e)
		}
	}
}

// Close stops the background persistence goroutine started by WithPersister.
// It is a no-op (and safe to call multiple times, and on a buffer with no
// persister). After Close returns, further Append calls stop dispatching to
// the persister (the in-memory ring keeps working). Entries already queued
// but not yet written are dropped — durability is best-effort by design.
func (b *Buffer) Close() {
	b.closeOnce.Do(func() {
		if b.persistStop == nil {
			return
		}
		close(b.persistStop)
		<-b.persistDone
	})
}

// Append adds a log entry and returns its assigned id. The timestamp defaults
// to now when zero. An empty level defaults to "info". Actor and IP are empty;
// for audit/system attribution use AppendWith.
func (b *Buffer) Append(level, message string, ts ...time.Time) Entry {
	return b.AppendWith(level, message, "", "", ts...)
}

// AppendWith adds a log entry with optional actor (authenticated principal)
// and client IP, returning its assigned id. The timestamp defaults to now
// when zero. An empty level defaults to "info". Use this for audit entries
// where the actor and source IP matter for accountability.
func (b *Buffer) AppendWith(level, message, actor, ip string, ts ...time.Time) Entry {
	now := time.Now()
	if len(ts) > 0 && !ts[0].IsZero() {
		now = ts[0]
	}
	if strings.TrimSpace(level) == "" {
		level = "info"
	}
	e := Entry{
		ID:      b.nextID.Add(1),
		Time:    now,
		Level:   strings.ToLower(level),
		Message: message,
		Actor:   actor,
		IP:      ip,
	}
	return b.AppendEntry(e)
}

func (b *Buffer) AppendEntry(e Entry) Entry {
	if e.ID == 0 {
		e.ID = b.nextID.Add(1)
	}
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	if e.Level == "" {
		e.Level = "info"
	}
	b.mu.Lock()
	// Write into the next slot. When full, overwrite the oldest and advance head.
	writeIdx := (b.head + b.count) % b.capacity
	if b.count == b.capacity {
		b.entries[writeIdx] = e
		b.head = (b.head + 1) % b.capacity
	} else {
		b.entries[writeIdx] = e
		b.count++
	}
	b.mu.Unlock()
	// C6: durable best-effort persistence. Dispatch to the bounded background
	// queue; a full queue drops the entry rather than blocking the hot audit
	// path (the in-memory ring already holds it for /api/logs). No queue means
	// no persister is wired and this is a pure in-memory append.
	if b.persistQueue != nil {
		select {
		case b.persistQueue <- e:
		default:
			b.dropped.Add(1)
		}
	}
	return e
}

func (b *Buffer) Dropped() uint64 { return b.dropped.Load() }

// List returns up to limit entries, filtered by level ("" = all, one of
// all/audit/info/warn/error; "all" means no level filter) and a case-insensitive
// search substring. The result is in newest-first order so the UI renders the
// most recent line on top. A limit <= 0 returns up to 100 entries.
func (b *Buffer) List(limit int, level string, search string) []Entry {
	level = strings.ToLower(strings.TrimSpace(level))
	search = strings.ToLower(search)
	if level == "all" {
		level = ""
	}
	if limit <= 0 {
		limit = 100
	}
	b.mu.Lock()
	// Iterate newest-first: the newest entry is at (head + count - 1) % capacity.
	out := make([]Entry, 0, limit)
	for i := b.count - 1; i >= 0 && len(out) < limit; i-- {
		e := b.entries[(b.head+i)%b.capacity]
		if level != "" && e.Level != level {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(e.Message), search) {
			continue
		}
		out = append(out, e)
	}
	b.mu.Unlock()
	return out
}

// Len returns the current number of stored entries.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.count
}

// Count returns the number of entries matching the level + search filters,
// without materializing the entries themselves. It is the filtered analogue
// of Len and the pagination-total counterpart to List: callers that page
// through List(limit, …) use Count(…) to know how many matching entries exist
// in total so the UI can render "page X of Y". level/search use the same
// semantics as List (case-insensitive; "all"/"" = no level filter).
func (b *Buffer) Count(level string, search string) int {
	level = strings.ToLower(strings.TrimSpace(level))
	search = strings.ToLower(search)
	if level == "all" {
		level = ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if level == "" && search == "" {
		return b.count
	}
	n := 0
	for i := 0; i < b.count; i++ {
		e := b.entries[(b.head+i)%b.capacity]
		if level != "" && e.Level != level {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(e.Message), search) {
			continue
		}
		n++
	}
	return n
}
