package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNodesExportCSV is the regression guard for the CSV export endpoint. It
// verifies: (1) the endpoint is reachable by an authenticated admin and returns
// 200 with text/csv content type + a UTF-8 BOM (so Excel opens it correctly);
// (2) the body starts with the documented header row; (3) every seeded node
// appears as a row. rbacAllowed lets every role read it; here we exercise the
// admin path.
func TestNodesExportCSV(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/nodes/export", tok)
	require.Equal(t, http.StatusOK, w.Code, "export body: %s", w.Body.String())
	assert.Contains(t, w.Header().Get("Content-Type"), "text/csv", "CSV content type")
	assert.Contains(t, w.Header().Get("Content-Disposition"), "astroxy-nodes.csv", "attachment filename")
	body := w.Body.String()
	// UTF-8 BOM so Excel decodes non-ASCII node names/countries correctly.
	assert.True(t, hasBOM(w.Body.Bytes()), "CSV export begins with a UTF-8 BOM")
	// Header row is present and matches the documented column order.
	assert.Contains(t, body, "id,name,host,port,protocol,country,country_code,region,tier,status,enabled,anonymity,latency_ms,source,success_count,failure_count,forward_success,forward_failure,latest_error")
	// Each seeded node host appears as a row.
	assert.Contains(t, body, "1.1.1.1", "seeded node 1.1.1.1 row present")
	assert.Contains(t, body, "2.2.2.2", "seeded node 2.2.2.2 row present")
	assert.Contains(t, body, "3.3.3.3", "seeded node 3.3.3.3 row present")
}

// TestNodesExportRejectsUnknownFormat verifies a non-csv format is rejected
// with 400 rather than silently falling back to JSON.
func TestNodesExportRejectsUnknownFormat(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	w := do(s, "GET", "/api/nodes/export?format=xml", tok)
	assert.Equal(t, http.StatusBadRequest, w.Code, "unknown format rejected; body: %s", w.Body.String())
}

// hasBOM reports whether b starts with the UTF-8 BOM (0xEF 0xBB 0xBF). The CSV
// export writes one so Excel opens non-ASCII node names correctly.
func hasBOM(b []byte) bool {
	return len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF
}
