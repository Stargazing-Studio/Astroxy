package api

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// metricLineReAPI matches one emitted sample line: name{labels} value OR name value.
var metricLineReAPI = regexp.MustCompile(`^([a-z_]+)(\{[^}]*\})?\s+([0-9eE+\-.]+)$`)

// parsePromTextAPI parses exposition text into a map of family name -> {help, type, samples}.
// Mirrors the parser in the metrics package tests but kept local so this test does not depend
// on unexported helpers in another package.
func parsePromTextAPI(t *testing.T, text string) map[string]struct {
	help    string
	typ     string
	samples []map[string]string
} {
	t.Helper()
	type family struct {
		help    string
		typ     string
		samples []map[string]string
	}
	families := map[string]family{}
	lines := strings.Split(text, "\n")
	var currentName string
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
			currentName = parts[0]
		case strings.HasPrefix(line, "# TYPE "):
			rest := strings.TrimPrefix(line, "# TYPE ")
			parts := strings.SplitN(rest, " ", 2)
			require.Len(t, parts, 2, "TYPE line: %q", line)
			f := families[parts[0]]
			f.typ = parts[1]
			families[parts[0]] = f
			currentName = parts[0]
		default:
			m := metricLineReAPI.FindStringSubmatch(line)
			require.NotNilf(t, m, "unparseable sample line: %q", line)
			name := m[1]
			_, err := strconv.ParseFloat(m[3], 64)
			require.NoErrorf(t, err, "value not a float: %q (line %q)", m[3], line)
			f := families[name]
			f.samples = append(f.samples, parseLabelsAPI(m[2]))
			families[name] = f
			currentName = name
		}
		_ = currentName
	}
	out := map[string]struct {
		help    string
		typ     string
		samples []map[string]string
	}{}
	for k, v := range families {
		out[k] = struct {
			help    string
			typ     string
			samples []map[string]string
		}{v.help, v.typ, v.samples}
	}
	return out
}

func parseLabelsAPI(s string) map[string]string {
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

// TestMetricsEndpointPublic verifies that /api/metrics is reachable without auth,
// returns the correct content-type, and emits valid Prometheus exposition text
// covering all required metric families.
func TestMetricsEndpointPublic(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)

	// Record some activity so the non-store metrics have non-zero values.
	m := s.metrics
	m.RecordTraffic("n1", 100, 200)
	m.RecordCheckResult(2*time.Second, 5, 10)
	m.RecordFetchResult("src-a", 3*time.Second, nil)
	m.RecordForwardSuccess()
	m.RecordForwardFailure()

	// /api/metrics is public (no Authorization header).
	w := do(s, http.MethodGet, "/api/metrics", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "text/plain; version=0.0.4; charset=utf-8", w.Header().Get("content-type"))
	require.NotEmpty(t, w.Body.String())

	families := parsePromTextAPI(t, w.Body.String())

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
	}
	for _, name := range required {
		f, ok := families[name]
		require.Truef(t, ok, "missing metric family %q", name)
		assert.NotEmpty(t, f.help, "missing HELP for %q", name)
		assert.NotEmpty(t, f.typ, "missing TYPE for %q", name)
		assert.NotEmpty(t, f.samples, "no samples for %q", name)
	}

	// astroxy_up is a gauge == 1 (process up).
	up := families["astroxy_up"]
	assert.Equal(t, "gauge", up.typ)
	require.Len(t, up.samples, 1)
	assert.Equal(t, "1", sampleValue(t, w.Body.String(), "astroxy_up", nil))

	// astroxy_nodes_alive == healthy count (2 from seed).
	assert.Equal(t, "2", sampleValue(t, w.Body.String(), "astroxy_nodes_alive", nil))

	// astroxy_nodes_total has a sample per status label.
	nt := families["astroxy_nodes_total"]
	require.GreaterOrEqual(t, len(nt.samples), 4)
	statusVals := map[string]string{}
	for _, labels := range nt.samples {
		statusVals[labels["status"]] = sampleValue(t, w.Body.String(), "astroxy_nodes_total", labels)
	}
	assert.Equal(t, "2", statusVals["healthy"])
	assert.Equal(t, "1", statusVals["unavailable"])

	// astroxy_traffic_bytes_total has upload + download labels.
	tt := families["astroxy_traffic_bytes_total"]
	require.GreaterOrEqual(t, len(tt.samples), 2)
	dirVals := map[string]string{}
	for _, labels := range tt.samples {
		dirVals[labels["direction"]] = sampleValue(t, w.Body.String(), "astroxy_traffic_bytes_total", labels)
	}
	assert.Equal(t, "100", dirVals["upload"])
	assert.Equal(t, "200", dirVals["download"])

	// astroxy_check_duration_seconds == 2.0 (integer emission).
	assert.Equal(t, "2", sampleValue(t, w.Body.String(), "astroxy_check_duration_seconds", nil))
	// astroxy_check_alive_ratio == 0.5.
	assert.Equal(t, "0.5", sampleValue(t, w.Body.String(), "astroxy_check_alive_ratio", nil))

	// astroxy_forward_requests_total has success + failure labels.
	fr := families["astroxy_forward_requests_total"]
	require.GreaterOrEqual(t, len(fr.samples), 2)
	outcomeVals := map[string]string{}
	for _, labels := range fr.samples {
		outcomeVals[labels["outcome"]] = sampleValue(t, w.Body.String(), "astroxy_forward_requests_total", labels)
	}
	assert.Equal(t, "1", outcomeVals["success"])
	assert.Equal(t, "1", outcomeVals["failure"])

	// astroxy_fetch_duration_seconds has a sample per source.
	fd := families["astroxy_fetch_duration_seconds"]
	require.Len(t, fd.samples, 1)
	assert.Equal(t, "3", sampleValue(t, w.Body.String(), "astroxy_fetch_duration_seconds", fd.samples[0]))
}

// TestMetricsEndpointNilMetrics verifies the handler degrades to astroxy_up 0
// when no metrics store is wired.
func TestMetricsEndpointNilMetrics(t *testing.T) {
	st := store.NewMemStore()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	// Mirror the loaded-config default so the /api/metrics route is registered;
	// this test asserts the nil-metrics handler, not the disabled-metrics gate.
	cfg.EnableMetrics = true
	s := New(st, &fakeScheduler{jobID: "j"}, cfg, "")
	// s.metrics is nil.

	w := do(s, http.MethodGet, "/api/metrics", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "astroxy_up 0")
}

// sampleValue re-scans the text for the line matching name+labels and returns the
// raw value string. Returns "" when not found.
func sampleValue(t *testing.T, text string, name string, labels map[string]string) string {
	t.Helper()
	wantLabel := renderLabelsAPI(labels)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		if !strings.HasPrefix(line, name) {
			continue
		}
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
		return valPart
	}
	require.Failf(t, "sample not found", "name=%q labels=%q", name, wantLabel)
	return ""
}

func renderLabelsAPI(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	// Stable order — sort.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j-1] > keys[j]; j-- {
			keys[j-1], keys[j] = keys[j], keys[j-1]
		}
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString(`="`)
		b.WriteString(labels[k])
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}
