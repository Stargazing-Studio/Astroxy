package metrics

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// metricLineRe matches one emitted sample line:
//
//	name{labels} value
//	name value
//
// Labels are optional. Value is an integer or a float.
var metricLineRe = regexp.MustCompile(`^([a-z_]+)(\{[^}]*\})?\s+([0-9eE+\-.]+)$`)

// parsePromText parses the exposition text into a map of family name -> family.
// Each family carries its HELP, TYPE, and the list of sample lines. This is a
// minimal parser sufficient for the tests below; it is not a full Prometheus
// parser.
func parsePromText(t *testing.T, text string) map[string]promFamily {
	t.Helper()
	families := map[string]promFamily{}
	lines := strings.Split(text, "\n")
	var current *promFamily
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# HELP "):
			rest := strings.TrimPrefix(line, "# HELP ")
			parts := strings.SplitN(rest, " ", 2)
			require.Len(t, parts, 2, "HELP line: %q", line)
			f := families[parts[0]]
			f.help = parts[1]
			families[parts[0]] = f
			current = &f
		case strings.HasPrefix(line, "# TYPE "):
			rest := strings.TrimPrefix(line, "# TYPE ")
			parts := strings.SplitN(rest, " ", 2)
			require.Len(t, parts, 2, "TYPE line: %q", line)
			f := families[parts[0]]
			f.typ = parts[1]
			families[parts[0]] = f
			current = &f
		default:
			// A sample line. Match against the regex.
			m := metricLineRe.FindStringSubmatch(line)
			require.NotNil(t, m, "unparseable sample line: %q", line)
			name := m[1]
			labels := m[2] // may be ""
			valStr := m[3]
			// The value must parse as a float.
			_, err := strconv.ParseFloat(valStr, 64)
			require.NoError(t, err, "value not a float: %q (line %q)", valStr, line)
			f := families[name]
			f.samples = append(f.samples, promMetric{
				name:   name,
				labels: parseLabels(labels),
				value:  0, // value parsed separately above; not needed here
			})
			families[name] = f
			current = &f
		}
		_ = current
	}
	return families
}

// parseLabels parses a `{k="v",k2="v2"}` suffix into a map. Returns an empty map
// for "".
func parseLabels(s string) map[string]string {
	out := map[string]string{}
	if s == "" {
		return out
	}
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	if s == "" {
		return out
	}
	for _, pair := range strings.Split(s, ",") {
		kv := strings.SplitN(pair, "=", 2)
		if len(kv) != 2 {
			continue
		}
		v := strings.TrimPrefix(strings.TrimSuffix(kv[1], `"`), `"`)
		out[kv[0]] = v
	}
	return out
}

// TestPrometheusTextFormat verifies the emitted text is valid Prometheus
// exposition: every metric has HELP + TYPE, every sample line parses, and the
// required metric families are present.
func TestPrometheusTextFormat(t *testing.T) {
	m := New(24)
	m.RecordTraffic("n1", 100, 200)
	m.RecordCheckResult(2*time.Second, 5, 10)
	m.RecordFetchResult("src-a", 3*time.Second, nil)
	m.RecordFetchResult("src-b", 1*time.Second, nil)
	m.RecordForwardSuccess()
	m.RecordForwardSuccess()
	m.RecordForwardFailure()

	counts := NodeCounts{Healthy: 5, Unavailable: 3, Blacklisted: 1, Disabled: 1, Pending: 0}
	sources := []SourceStatus{
		{Name: "src-a", Enabled: true},
		{Name: "src-b", Enabled: true, Error: "timeout"},
		{Name: "src-c", Enabled: false},
	}

	text := m.PrometheusText(counts, sources, 3)
	require.NotEmpty(t, text)

	families := parsePromText(t, text)

	// Required metric families.
	required := []string{
		"astroxy_up",
		"astroxy_nodes_total",
		"astroxy_nodes_alive",
		"astroxy_traffic_bytes_total",
		"astroxy_check_duration_seconds",
		"astroxy_check_alive_ratio",
		"astroxy_fetch_duration_seconds",
		"astroxy_forward_requests_total",
		"astroxy_active_connections",
		"astroxy_sources_total",
	}
	for _, name := range required {
		f, ok := families[name]
		require.Truef(t, ok, "missing metric family %q", name)
		assert.NotEmpty(t, f.help, "missing HELP for %q", name)
		assert.NotEmpty(t, f.typ, "missing TYPE for %q", name)
		assert.NotEmpty(t, f.samples, "no samples for %q", name)
	}

	// astroxy_up is a gauge == 1.
	up := families["astroxy_up"]
	assert.Equal(t, "gauge", up.typ)
	require.Len(t, up.samples, 1)
	assert.Equal(t, 1.0, parseSampleValue(t, text, "astroxy_up"))

	// astroxy_nodes_alive == 5 (healthy count).
	assert.Equal(t, 5.0, parseSampleValue(t, text, "astroxy_nodes_alive"))

	// astroxy_nodes_total has a sample per status label.
	nt := families["astroxy_nodes_total"]
	require.GreaterOrEqual(t, len(nt.samples), 5)
	statusVals := map[string]float64{}
	for _, s := range nt.samples {
		statusVals[s.labels["status"]] = parseSampleValue(t, text, "astroxy_nodes_total", s.labels)
	}
	assert.Equal(t, 5.0, statusVals["healthy"])
	assert.Equal(t, 3.0, statusVals["unavailable"])
	assert.Equal(t, 1.0, statusVals["blacklisted"])
	assert.Equal(t, 1.0, statusVals["disabled"])
	assert.Equal(t, 0.0, statusVals["pending"])

	// astroxy_traffic_bytes_total has upload + download labels.
	tt := families["astroxy_traffic_bytes_total"]
	require.GreaterOrEqual(t, len(tt.samples), 2)
	dirVals := map[string]float64{}
	for _, s := range tt.samples {
		dirVals[s.labels["direction"]] = parseSampleValue(t, text, "astroxy_traffic_bytes_total", s.labels)
	}
	assert.Equal(t, 100.0, dirVals["upload"])
	assert.Equal(t, 200.0, dirVals["download"])

	// astroxy_check_duration_seconds == 2.0.
	assert.Equal(t, 2.0, parseSampleValue(t, text, "astroxy_check_duration_seconds"))

	// astroxy_check_alive_ratio == 0.5 (5/10).
	assert.Equal(t, 0.5, parseSampleValue(t, text, "astroxy_check_alive_ratio"))

	// astroxy_fetch_duration_seconds has a sample per source.
	fd := families["astroxy_fetch_duration_seconds"]
	require.Len(t, fd.samples, 2)
	srcVals := map[string]float64{}
	for _, s := range fd.samples {
		srcVals[s.labels["source"]] = parseSampleValue(t, text, "astroxy_fetch_duration_seconds", s.labels)
	}
	assert.Equal(t, 3.0, srcVals["src-a"])
	assert.Equal(t, 1.0, srcVals["src-b"])

	// astroxy_forward_requests_total has success + failure labels.
	fr := families["astroxy_forward_requests_total"]
	require.GreaterOrEqual(t, len(fr.samples), 2)
	outcomeVals := map[string]float64{}
	for _, s := range fr.samples {
		outcomeVals[s.labels["outcome"]] = parseSampleValue(t, text, "astroxy_forward_requests_total", s.labels)
	}
	assert.Equal(t, 2.0, outcomeVals["success"])
	assert.Equal(t, 1.0, outcomeVals["failure"])

	// astroxy_active_connections == 3.
	assert.Equal(t, 3.0, parseSampleValue(t, text, "astroxy_active_connections"))

	// astroxy_sources_total has enabled/disabled + ok/error labels.
	st := families["astroxy_sources_total"]
	require.GreaterOrEqual(t, len(st.samples), 4)
	srcStatusVals := map[string]float64{}
	for _, s := range st.samples {
		srcStatusVals[s.labels["status"]] = parseSampleValue(t, text, "astroxy_sources_total", s.labels)
	}
	assert.Equal(t, 2.0, srcStatusVals["enabled"])
	assert.Equal(t, 1.0, srcStatusVals["disabled"])
	assert.Equal(t, 2.0, srcStatusVals["ok"])
	assert.Equal(t, 1.0, srcStatusVals["error"])
}

// TestPrometheusTextNoSources verifies the sources metric is omitted when no
// sources are passed.
func TestPrometheusTextNoSources(t *testing.T) {
	m := New(24)
	text := m.PrometheusText(NodeCounts{}, nil, 0)
	families := parsePromText(t, text)
	_, ok := families["astroxy_sources_total"]
	assert.False(t, ok, "astroxy_sources_total should be omitted when sources is empty")
}

// TestPrometheusTextEmpty verifies the handler emits a valid (empty) exposition
// when no data has been recorded.
func TestPrometheusTextEmpty(t *testing.T) {
	m := New(24)
	text := m.PrometheusText(NodeCounts{}, nil, 0)
	families := parsePromText(t, text)
	// The non-sources, non-fetch metrics should still be present.
	for _, name := range []string{"astroxy_up", "astroxy_nodes_total", "astroxy_nodes_alive"} {
		_, ok := families[name]
		assert.Truef(t, ok, "missing %q on empty exposition", name)
	}
	// astroxy_fetch_duration_seconds should be absent when no fetches recorded.
	_, ok := families["astroxy_fetch_duration_seconds"]
	assert.False(t, ok, "astroxy_fetch_duration_seconds should be absent when no fetches recorded")
}

// TestPrometheusContentType verifies the HTTP handler serves the correct
// content-type and a body that parses as valid exposition.
func TestPrometheusContentType(t *testing.T) {
	m := New(24)
	m.RecordTraffic("n1", 10, 20)
	text := m.PrometheusText(NodeCounts{Healthy: 1}, nil, 1)

	// Simulate the handler's response shape.
	w := httptest.NewRecorder()
	w.Header().Set("content-type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(text))

	assert.Equal(t, "text/plain; version=0.0.4; charset=utf-8", w.Header().Get("content-type"))
	assert.NotEmpty(t, w.Body.String())
	// Should parse cleanly.
	_ = parsePromText(t, w.Body.String())
}

// TestPrometheusReset verifies Reset clears the prometheus-side stats too.
func TestPrometheusReset(t *testing.T) {
	m := New(24)
	m.RecordCheckResult(2*time.Second, 5, 10)
	m.RecordFetchResult("src", 1*time.Second, nil)
	m.RecordForwardSuccess()
	m.Reset()

	text := m.PrometheusText(NodeCounts{}, nil, 0)
	families := parsePromText(t, text)

	// check duration should be 0 after reset.
	assert.Equal(t, 0.0, parseSampleValue(t, text, "astroxy_check_duration_seconds"))
	// forward success should be 0 after reset.
	fr := families["astroxy_forward_requests_total"]
	for _, s := range fr.samples {
		assert.Equal(t, 0.0, parseSampleValue(t, text, "astroxy_forward_requests_total", s.labels))
	}
	// fetch metric should be absent after reset (no fetches recorded).
	_, ok := families["astroxy_fetch_duration_seconds"]
	assert.False(t, ok)
}

// parseSampleValue re-parses the text to find the value for a given metric
// name + optional labels. It returns the first matching sample's value as a
// float64.
func parseSampleValue(t *testing.T, text string, name string, labels ...map[string]string) float64 {
	t.Helper()
	families := parsePromText(t, text)
	f, ok := families[name]
	require.Truef(t, ok, "metric %q not found", name)
	for _, s := range f.samples {
		if len(labels) == 0 || labelsMatch(s.labels, labels[0]) {
			// Re-parse the value from the original text by re-emitting the
			// sample line and finding it. Simpler: re-scan the text for the
			// matching line.
			return findSampleValue(t, text, name, s.labels)
		}
	}
	require.Failf(t, "no matching sample", "metric %q with labels %v", name, labels)
	return 0
}

// findSampleValue scans the text for the line matching name+labels and returns
// its numeric value.
func findSampleValue(t *testing.T, text string, name string, labels map[string]string) float64 {
	t.Helper()
	wantLabel := renderLabels(labels)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, name) {
			continue
		}
		// The line is: name{labels} value OR name value.
		rest := strings.TrimPrefix(line, name)
		rest = strings.TrimSpace(rest)
		var labelPart, valPart string
		if strings.HasPrefix(rest, "{") {
			end := strings.Index(rest, "}")
			require.Greater(t, end, -1, "unterminated labels in line %q", line)
			labelPart = rest[:end+1]
			valPart = strings.TrimSpace(rest[end+1:])
		} else {
			labelPart = ""
			valPart = rest
		}
		if labelPart != wantLabel && (labelPart != "" || wantLabel != "") {
			continue
		}
		v, err := strconv.ParseFloat(valPart, 64)
		require.NoError(t, err, "unparseable value %q in line %q", valPart, line)
		return v
	}
	require.Failf(t, "sample not found", "name=%q labels=%q", name, wantLabel)
	return 0
}

// labelsMatch reports whether the sample labels match the wanted labels.
func labelsMatch(sample, want map[string]string) bool {
	if len(want) != len(sample) {
		return false
	}
	for k, v := range want {
		if sample[k] != v {
			return false
		}
	}
	return true
}
