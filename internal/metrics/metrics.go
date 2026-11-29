// Package metrics holds in-memory runtime counters for the proxy pool: per-node
// upload/download totals, success/failure counts, active connections,
// five-second traffic rates, and an aggregate traffic time-series ring buffer used by
// /api/traffic. It is thread-safe and dependency-free.
//
// The entry listener and scheduler record outcomes here; the API reads
// Snapshot values. The package is purely in-memory — counters reset on
// restart, which matches the contract's "current" semantics.
package metrics

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	speedWindowSeconds = 5

	// defaultSeriesBuckets is the default number of per-hour traffic buckets
	// kept for /api/traffic (168h = one week of hourly buckets).
	defaultSeriesBuckets = 168

	// seriesBucket is the granularity of the aggregate traffic ring buffer. The
	// contract specifies per-hour buckets for /api/traffic.
	seriesBucket = time.Hour

	// defaultTrafficWindowHours is the default window length (in hours) returned
	// by TrafficSeries when the caller asks for none (hours <= 0). A 24h window
	// matches the dashboard's default traffic chart span.
	defaultTrafficWindowHours = 24
)

// nodeStats is the per-node counter set.
type nodeStats struct {
	reliability        float64
	reliabilitySamples int
	reliabilityAt      time.Time
	observedSince      time.Time
	outcomeMu          sync.Mutex
	outcomes           [outcomeMinutes]outcomeBucket
	upload             atomic.Uint64
	download           atomic.Uint64
	success            atomic.Int64
	failure            atomic.Int64
	active             atomic.Int64
	speedMu            sync.Mutex
	speed              [speedWindowSeconds]speedSample
	failStreak         atomic.Int64 // consecutive failures for blacklist decisions
}

type speedSample struct {
	second   int64
	upload   uint64
	download uint64
}

// Bucket is one aggregate traffic sample in the time-series ring.
type Bucket struct {
	Timestamp time.Time `json:"timestamp"`
	Upload    uint64    `json:"upload"`
	Download  uint64    `json:"download"`
}

// Metrics is the thread-safe counter store.
type Metrics struct {
	mu   sync.Mutex
	now  func() time.Time
	node map[string]*nodeStats

	// Aggregate traffic time-series ring (per-hour buckets).
	seriesMu  sync.Mutex
	series    []Bucket
	seriesCap int

	// Totals across all nodes (cumulative bytes since start).
	totalUpload   atomic.Uint64
	totalDownload atomic.Uint64

	// --- Prometheus exposition runtime statistics --------------------------
	// These are updated infrequently (once per check/fetch/forward) and read
	// together by PrometheusText. Guarded by their own mutexes so a /metrics
	// scrape never sees a half-updated snapshot.

	checkMu  sync.Mutex
	checkDur float64 // last check run wall-clock duration (seconds)
	checkAli int     // alive count from the last run
	checkTot int     // total count from the last run
	checkRat float64 // alive/total ratio from the last run

	fetchMu sync.Mutex
	fetch   map[string]*sourceFetch

	forwardMu sync.Mutex
	forward   forwardTotals
}

// New creates a Metrics store. seriesBuckets <= 0 uses the default.
func New(seriesBuckets int) *Metrics {
	if seriesBuckets <= 0 {
		seriesBuckets = defaultSeriesBuckets
	}
	return &Metrics{
		now:       time.Now,
		node:      make(map[string]*nodeStats),
		seriesCap: seriesBuckets,
	}
}

// WithClock injects a clock for tests.
func (m *Metrics) WithClock(f func() time.Time) *Metrics {
	m.now = f
	return m
}

// stats creates counters only on the write path.
func (m *Metrics) stats(id string) *nodeStats {
	m.mu.Lock()
	s, ok := m.node[id]
	if !ok {
		s = &nodeStats{observedSince: m.now()}
		m.node[id] = s
	}
	m.mu.Unlock()
	return s
}

// RecordTraffic adds upload/download byte counters for a node and updates the
// aggregate time-series and recent speeds. The active connection is assumed
// accounted for by the caller via IncActive/DecActive.
func (m *Metrics) RecordTraffic(nodeID string, upload, download uint64) {
	if upload == 0 && download == 0 {
		return
	}
	s := m.stats(nodeID)
	s.upload.Add(upload)
	s.download.Add(download)
	m.totalUpload.Add(upload)
	m.totalDownload.Add(download)
	m.appendSeries(upload, download)
	m.updateSpeed(s, upload, download)
}

func (m *Metrics) updateSpeed(s *nodeStats, upload, download uint64) {
	second := m.now().Unix()
	index := (second%speedWindowSeconds + speedWindowSeconds) % speedWindowSeconds
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	sample := &s.speed[index]
	if sample.second != second {
		*sample = speedSample{second: second}
	}
	sample.upload += upload
	sample.download += download
}

// RecordSuccess increments the node's success counter and resets the fail streak.
func (m *Metrics) RecordSuccess(nodeID string) {
	s := m.stats(nodeID)
	s.success.Add(1)
	m.recordRecent(s, true)
	s.failStreak.Store(0)
}

// RecordFailure increments the node's failure counter and the fail streak, and
// returns the current consecutive-failure count (used for auto-blacklist).
func (m *Metrics) RecordFailure(nodeID string) int64 {
	s := m.stats(nodeID)
	s.failure.Add(1)
	m.recordRecent(s, false)
	return s.failStreak.Add(1)
}

// FailStreak returns the current consecutive failure count.
func (m *Metrics) FailStreak(nodeID string) int64 {
	s := m.stats(nodeID)
	return s.failStreak.Load()
}

// ResetFailStreak zeroes the consecutive failure count (e.g. after a manual
// re-enable).
func (m *Metrics) ResetFailStreak(nodeID string) {
	s := m.stats(nodeID)
	s.failStreak.Store(0)
}

// IncActive / DecActive track the live connection count for a node.
func (m *Metrics) IncActive(nodeID string) { m.stats(nodeID).active.Add(1) }
func (m *Metrics) DecActive(nodeID string) { m.stats(nodeID).active.Add(-1) }

// Active returns the live connection count for a node.
func (m *Metrics) Active(nodeID string) int64 {
	m.mu.Lock()
	s := m.node[nodeID]
	m.mu.Unlock()
	if s == nil {
		return 0
	}
	return s.active.Load()
}

// NodeSnapshot is the per-node read view.
type NodeSnapshot struct {
	ID              string
	Upload          uint64
	Download        uint64
	SuccessCount    int64
	FailureCount    int64
	Active          int64
	CurrentUpload   float64
	CurrentDownload float64
}

// Snapshot returns the per-node counters for nodeID.
func (m *Metrics) Snapshot(nodeID string) NodeSnapshot {
	m.mu.Lock()
	s := m.node[nodeID]
	m.mu.Unlock()
	if s == nil {
		return NodeSnapshot{ID: nodeID}
	}
	var cu, cd float64
	second := m.now().Unix()
	s.speedMu.Lock()
	for _, sample := range s.speed {
		if sample.second <= second && sample.second > second-speedWindowSeconds {
			cu += float64(sample.upload) / speedWindowSeconds
			cd += float64(sample.download) / speedWindowSeconds
		}
	}
	s.speedMu.Unlock()
	return NodeSnapshot{
		ID: nodeID, Upload: s.upload.Load(), Download: s.download.Load(),
		SuccessCount: s.success.Load(), FailureCount: s.failure.Load(),
		Active: s.active.Load(), CurrentUpload: cu, CurrentDownload: cd,
	}
}

// AllSnapshots returns per-node snapshots sorted by node ID for determinism.
func (m *Metrics) AllSnapshots() []NodeSnapshot {
	m.mu.Lock()
	ids := make([]string, 0, len(m.node))
	for id := range m.node {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	sort.Strings(ids)
	out := make([]NodeSnapshot, 0, len(ids))
	for _, id := range ids {
		out = append(out, m.Snapshot(id))
	}
	return out
}

// Totals returns the cumulative upload/download across all nodes.
func (m *Metrics) Totals() (upload, download uint64) {
	return m.totalUpload.Load(), m.totalDownload.Load()
}

// CurrentSpeeds averages the last five seconds of recorded bytes.
func (m *Metrics) CurrentSpeeds() (up, down float64) {
	for _, s := range m.AllSnapshots() {
		up += s.CurrentUpload
		down += s.CurrentDownload
	}
	return up, down
}

// appendSeries adds an aggregate traffic sample to the per-hour ring. The
// timestamp is truncated to the hour so repeated samples within the same hour
// accumulate into one bucket.
func (m *Metrics) appendSeries(upload, download uint64) {
	ts := m.now().Truncate(seriesBucket)
	m.seriesMu.Lock()
	defer m.seriesMu.Unlock()
	if len(m.series) > 0 {
		last := &m.series[len(m.series)-1]
		if last.Timestamp.Equal(ts) {
			last.Upload += upload
			last.Download += download
			return
		}
	}
	if len(m.series) >= m.seriesCap {
		m.series = m.series[1:]
	}
	m.series = append(m.series, Bucket{Timestamp: ts, Upload: upload, Download: download})
}

// TrafficSeries returns the per-hour traffic buckets for the last `hours`
// hours. The series is padded with zero buckets so a chart always renders a
// continuous line (per contract §7: synthesize zeros). The result is
// oldest-first and has exactly `hours` entries.
func (m *Metrics) TrafficSeries(hours int) []Bucket {
	if hours <= 0 {
		hours = defaultTrafficWindowHours
	}
	now := m.now().Truncate(seriesBucket)
	start := now.Add(-time.Duration(hours-1) * seriesBucket)
	buckets := hours

	m.seriesMu.Lock()
	// Copy the in-range samples into a map keyed by hour.
	idx := map[time.Time]Bucket{}
	for _, b := range m.series {
		if !b.Timestamp.Before(start) && !b.Timestamp.After(now) {
			idx[b.Timestamp] = b
		}
	}
	m.seriesMu.Unlock()

	out := make([]Bucket, 0, buckets)
	for i := 0; i < buckets; i++ {
		ts := start.Add(time.Duration(i) * seriesBucket)
		if b, ok := idx[ts]; ok {
			out = append(out, b)
		} else {
			out = append(out, Bucket{Timestamp: ts})
		}
	}
	return out
}

// Reset clears all counters (used by config reload / tests).
func (m *Metrics) Reset() {
	m.mu.Lock()
	m.node = make(map[string]*nodeStats)
	m.mu.Unlock()
	m.seriesMu.Lock()
	m.series = nil
	m.seriesMu.Unlock()
	m.totalUpload.Store(0)
	m.totalDownload.Store(0)
	m.checkMu.Lock()
	m.checkDur = 0
	m.checkAli = 0
	m.checkTot = 0
	m.checkRat = 0
	m.checkMu.Unlock()
	m.fetchMu.Lock()
	m.fetch = nil
	m.fetchMu.Unlock()
	m.forwardMu.Lock()
	m.forward = forwardTotals{}
	m.forwardMu.Unlock()
}

// RemoveNode drops the counters for a deleted node.
func (m *Metrics) RemoveNode(nodeID string) {
	m.mu.Lock()
	delete(m.node, nodeID)
	m.mu.Unlock()
}
