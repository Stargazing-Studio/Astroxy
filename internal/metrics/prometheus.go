// This file implements the Prometheus 0.0.4 text exposition renderer for the
// in-memory metrics package: PrometheusText assembles per-node + aggregate
// counters (alive/total, traffic, check duration, per-source fetch duration,
// forward success/failure, active connections, source status) into the
// deterministic, sorted text format a Prometheus (or VictoriaMetrics / Grafana
// Agent) scraper consumes. No external library is used; the format is simple
// enough to emit by hand and keeping the dependency surface minimal is a
// project goal.
package metrics

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// promMetric is one emitted line (name + labels + value). The HELP/TYPE metadata
// is emitted separately by PrometheusText so it appears exactly once per name.
type promMetric struct {
	name   string
	labels map[string]string
	value  float64
}

// promFamily groups a metric name with its HELP/TYPE metadata and samples.
type promFamily struct {
	help    string
	typ     string // "gauge" | "counter"
	samples []promMetric
}

// --- runtime statistics tracked by the metrics package ---------------------
//
// The Metrics struct already tracks per-node traffic + success/failure. The
// Prometheus exposition additionally needs:
//   - last check duration + alive ratio (set by the scheduler after a run)
//   - per-source fetch duration (set by the scheduler after each source fetch)
//   - aggregate forward success/failure counters (set by the entry listener)
//
// These live on the Metrics struct so a single /metrics scrape sees a
// consistent snapshot. All access is mutex-guarded (not atomic) because the
// values are updated infrequently (once per check/fetch/forward) and the
// Prometheus handler reads them together.

// sourceFetch is the per-source fetch statistics recorded by
// RecordFetchResult and read by PrometheusText for the
// astroxy_fetch_duration_seconds metric.
type sourceFetch struct {
	durationSeconds float64
	lastError       string
	lastAt          time.Time
}

// forwardTotals is the aggregate forward success/failure counters incremented
// by RecordForwardSuccess/RecordForwardFailure and emitted by PrometheusText
// as astroxy_forward_requests_total.
type forwardTotals struct {
	success uint64
	failure uint64
}

// statsMu guards the runtime statistics below.
type statsMu struct{ sync.Mutex }

// RecordCheckResult records the outcome of a scheduler check run: the
// wall-clock duration and the alive/total ratio. Called once at the end of
// each run by the scheduler; the values back the astroxy_check_duration_seconds
// and astroxy_check_alive_ratio metrics.
func (m *Metrics) RecordCheckResult(duration time.Duration, alive, total int) {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	m.checkDur = duration.Seconds()
	m.checkAli = alive
	m.checkTot = total
	if total > 0 {
		m.checkRat = float64(alive) / float64(total)
	} else {
		m.checkRat = 0
	}
}

// RecordFetchResult records the per-source fetch duration (and last error, if
// any). Called by the scheduler after each source fetch (runFetch /
// RefreshSource); the value backs the astroxy_fetch_duration_seconds metric
// labelled by source name. An empty source name is dropped (a misconfigured
// source without a name has no metric label).
func (m *Metrics) RecordFetchResult(source string, duration time.Duration, err error) {
	if source == "" {
		return
	}
	m.fetchMu.Lock()
	defer m.fetchMu.Unlock()
	if m.fetch == nil {
		m.fetch = make(map[string]*sourceFetch)
	}
	sf, ok := m.fetch[source]
	if !ok {
		sf = &sourceFetch{}
		m.fetch[source] = sf
	}
	sf.durationSeconds = duration.Seconds()
	sf.lastAt = m.now()
	if err != nil {
		sf.lastError = err.Error()
	} else {
		sf.lastError = ""
	}
}

// RecordForwardSuccess increments the aggregate forward success counter.
// Called by the entry listener when a proxied connection completes
// successfully; backs the astroxy_forward_requests_total{outcome="success"}
// counter.
func (m *Metrics) RecordForwardSuccess() {
	m.forwardMu.Lock()
	m.forward.success++
	m.forwardMu.Unlock()
}

// RecordForwardFailure increments the aggregate forward failure counter.
// Called by the entry listener when a proxied connection fails; backs the
// astroxy_forward_requests_total{outcome="failure"} counter.
func (m *Metrics) RecordForwardFailure() {
	m.forwardMu.Lock()
	m.forward.failure++
	m.forwardMu.Unlock()
}

// forwardTotals returns the aggregate forward success/failure counts. When the
// entry listener has explicitly recorded forward outcomes via
// RecordForwardSuccess/RecordForwardFailure (the preferred path), those counters
// are returned directly. When it has not (e.g. an older wiring that only drives
// the per-node RecordSuccess/RecordFailure), the totals are derived from the
// per-node success/failure snapshots so /metrics still reports non-zero forward
// counts.
func (m *Metrics) forwardTotals() (success, failure uint64) {
	m.forwardMu.Lock()
	success = m.forward.success
	failure = m.forward.failure
	m.forwardMu.Unlock()
	if success == 0 && failure == 0 {
		// Derive from per-node counters so deployments that only wire the
		// per-node Recorder methods still see forward counts on /metrics.
		for _, s := range m.AllSnapshots() {
			success += uint64(s.SuccessCount)
			failure += uint64(s.FailureCount)
		}
	}
	return success, failure
}

// NodeCounts is the node-by-status breakdown passed into PrometheusText from
// the store (the metrics package does not own the store). See PrometheusText.
type NodeCounts struct {
	Healthy     int
	Unavailable int
	Blacklisted int
	Disabled    int
	Pending     int
}

// SourceStatus is the per-source status for the astroxy_sources_total metric.
type SourceStatus struct {
	Name    string
	Enabled bool
	Error   string // non-empty when the last fetch errored
}

// PrometheusText renders the full exposition. counts is the node-by-status
// breakdown from the store; sources is the source list (nil/empty skips the
// sources metric). activeConns is the sum of live entry connections.
//
// The emitted metric families (in alphabetical render order) are:
//
//   - astroxy_active_connections      (gauge)   live entry forwards
//   - astroxy_check_alive_ratio       (gauge)   alive/total from last check
//   - astroxy_check_duration_seconds  (gauge)   last check run wall-clock
//   - astroxy_fetch_duration_seconds  (gauge)   per-source fetch duration
//   - astroxy_forward_requests_total  (counter) forwarded success/failure
//   - astroxy_nodes_alive             (gauge)   healthy node count
//   - astroxy_nodes_total             (gauge)   nodes by lifecycle status
//   - astroxy_sources_total           (gauge)   sources by status (when non-empty)
//   - astroxy_traffic_bytes_total     (counter) cumulative bytes by direction
//   - astroxy_up                      (gauge)   1 while the process is up
func (m *Metrics) PrometheusText(counts NodeCounts, sources []SourceStatus, activeConns int64) string {
	var families []promFamily

	// astroxy_up — 1 while the process is running.
	families = append(families, promFamily{
		help: "1 if the Astroxy process is up and serving.",
		typ:  "gauge",
		samples: []promMetric{
			{name: "astroxy_up", value: 1},
		},
	})

	// astroxy_nodes_total — by status.
	byStatus := []struct {
		status string
		n      int
	}{
		{"healthy", counts.Healthy},
		{"unavailable", counts.Unavailable},
		{"blacklisted", counts.Blacklisted},
		{"disabled", counts.Disabled},
		{"pending", counts.Pending},
	}
	var nodeSamples []promMetric
	for _, s := range byStatus {
		nodeSamples = append(nodeSamples, promMetric{
			name:   "astroxy_nodes_total",
			labels: map[string]string{"status": s.status},
			value:  float64(s.n),
		})
	}
	families = append(families, promFamily{
		help:    "Total nodes by lifecycle status (healthy/unavailable/blacklisted/disabled/pending).",
		typ:     "gauge",
		samples: nodeSamples,
	})

	// astroxy_nodes_alive — the healthy count as a single gauge.
	families = append(families, promFamily{
		help: "Alive (healthy) node count.",
		typ:  "gauge",
		samples: []promMetric{
			{name: "astroxy_nodes_alive", value: float64(counts.Healthy)},
		},
	})

	// astroxy_traffic_bytes_total — cumulative, by direction.
	totalUp, totalDown := m.Totals()
	families = append(families, promFamily{
		help: "Total bytes proxied since process start, by direction.",
		typ:  "counter",
		samples: []promMetric{
			{name: "astroxy_traffic_bytes_total", labels: map[string]string{"direction": "upload"}, value: float64(totalUp)},
			{name: "astroxy_traffic_bytes_total", labels: map[string]string{"direction": "download"}, value: float64(totalDown)},
		},
	})

	// astroxy_check_duration_seconds — last check run wall-clock duration.
	m.checkMu.Lock()
	checkDur := m.checkDur
	checkRatio := m.checkRat
	m.checkMu.Unlock()
	families = append(families, promFamily{
		help: "Wall-clock duration of the most recent check run, in seconds.",
		typ:  "gauge",
		samples: []promMetric{
			{name: "astroxy_check_duration_seconds", value: checkDur},
		},
	})

	// astroxy_check_alive_ratio — alive/total from the last check.
	families = append(families, promFamily{
		help: "Fraction of nodes alive in the most recent check run (0..1).",
		typ:  "gauge",
		samples: []promMetric{
			{name: "astroxy_check_alive_ratio", value: checkRatio},
		},
	})

	// astroxy_fetch_duration_seconds — per-source fetch duration.
	m.fetchMu.Lock()
	srcNames := make([]string, 0, len(m.fetch))
	for name := range m.fetch {
		srcNames = append(srcNames, name)
	}
	sort.Strings(srcNames)
	var fetchSamples []promMetric
	for _, name := range srcNames {
		sf := m.fetch[name]
		fetchSamples = append(fetchSamples, promMetric{
			name:   "astroxy_fetch_duration_seconds",
			labels: map[string]string{"source": name},
			value:  sf.durationSeconds,
		})
	}
	m.fetchMu.Unlock()
	if len(fetchSamples) > 0 {
		families = append(families, promFamily{
			help:    "Duration of the most recent fetch per source, in seconds.",
			typ:     "gauge",
			samples: fetchSamples,
		})
	}

	// astroxy_forward_requests_total — success/failure counters.
	fwdSuccess, fwdFailure := m.forwardTotals()
	families = append(families, promFamily{
		help: "Total forwarded proxied requests, by outcome.",
		typ:  "counter",
		samples: []promMetric{
			{name: "astroxy_forward_requests_total", labels: map[string]string{"outcome": "success"}, value: float64(fwdSuccess)},
			{name: "astroxy_forward_requests_total", labels: map[string]string{"outcome": "failure"}, value: float64(fwdFailure)},
		},
	})

	// astroxy_active_connections — live entry connections.
	families = append(families, promFamily{
		help: "Current active proxied connections through the entry listener.",
		typ:  "gauge",
		samples: []promMetric{
			{name: "astroxy_active_connections", value: float64(activeConns)},
		},
	})

	// astroxy_sources_total — by status (enabled/disabled, and error/ok).
	if len(sources) > 0 {
		var srcSamples []promMetric
		enabledCount, disabledCount, errCount, okCount := 0, 0, 0, 0
		for _, s := range sources {
			if s.Enabled {
				enabledCount++
			} else {
				disabledCount++
			}
			if s.Error != "" {
				errCount++
			} else {
				okCount++
			}
		}
		srcSamples = append(srcSamples,
			promMetric{name: "astroxy_sources_total", labels: map[string]string{"status": "enabled"}, value: float64(enabledCount)},
			promMetric{name: "astroxy_sources_total", labels: map[string]string{"status": "disabled"}, value: float64(disabledCount)},
			promMetric{name: "astroxy_sources_total", labels: map[string]string{"status": "ok"}, value: float64(okCount)},
			promMetric{name: "astroxy_sources_total", labels: map[string]string{"status": "error"}, value: float64(errCount)},
		)
		families = append(families, promFamily{
			help:    "Total configured sources, by status.",
			typ:     "gauge",
			samples: srcSamples,
		})
	}

	return renderExposition(families)
}

// renderExposition emits the families in the Prometheus text format. Families
// are sorted by name; samples within a family are sorted by label value for
// deterministic output (Prometheus itself does not require sorting, but
// deterministic output makes tests stable and diffs readable).
func renderExposition(families []promFamily) string {
	sort.Slice(families, func(i, j int) bool { return families[i].samples[0].name < families[j].samples[0].name })
	var b strings.Builder
	for _, fam := range families {
		// All samples in a family share the same name (by construction).
		name := fam.samples[0].name
		fmt.Fprintf(&b, "# HELP %s %s\n", name, escapeHelp(fam.help))
		fmt.Fprintf(&b, "# TYPE %s %s\n", name, fam.typ)
		// Sort samples within the family by their label signature for stable
		// output. When there are no labels the single sample is already sorted.
		samples := fam.samples
		if len(samples) > 1 {
			sorted := make([]promMetric, len(samples))
			copy(sorted, samples)
			sort.Slice(sorted, func(i, j int) bool {
				return labelSignature(sorted[i].labels) < labelSignature(sorted[j].labels)
			})
			samples = sorted
		}
		for _, s := range samples {
			fmt.Fprintf(&b, "%s%s %s\n", s.name, renderLabels(s.labels), formatValue(s.value))
		}
	}
	return b.String()
}

// renderLabels emits the `{k="v",...}` suffix, or "" when there are none.
// Label values are escaped per the Prometheus text format: backslash, double
// quote, and newline are escaped.
func renderLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(labels[k]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// labelSignature returns a stable string representation of a label set for
// sorting. It mirrors renderLabels but is only used as a sort key.
func labelSignature(labels map[string]string) string {
	return renderLabels(labels)
}

// escapeLabel escapes a label value per the Prometheus text format.
func escapeLabel(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return r.Replace(s)
}

// escapeHelp escapes a HELP string. Newlines are escaped; backslashes and double
// quotes are escaped too (the spec says backslash and newline).
func escapeHelp(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	return r.Replace(s)
}

// formatValue renders a float64 in a Prometheus-compatible way: integers are
// emitted without a decimal point (e.g. "12" not "12.000000"); non-integers use
// the minimal representation that round-trips.
func formatValue(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	// %g picks the shortest representation that round-trips for most values.
	return fmt.Sprintf("%g", v)
}
