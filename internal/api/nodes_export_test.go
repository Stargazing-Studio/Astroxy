package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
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

// --- F2: handleNodesBulk IDs cap ---------------------------------------------

// TestNodesBulkTooManyIDs verifies the F2 fix: POST /api/nodes/bulk rejects an
// IDs list longer than maxBulkNodes (500) with 400 rather than running an
// unbounded synchronous probe/delete loop that would block the API and pin
// checker capacity.
func TestNodesBulkTooManyIDs(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	// Build 501 unique IDs — one over the cap. Each ID is a short string so
	// the body stays well under decodeJSON's 1 MiB limit (the real abuse
	// vector is many short IDs, not a few huge ones).
	ids := make([]string, maxBulkNodes+1)
	for i := range ids {
		ids[i] = "id-" + itoaN(i)
	}
	idsJSON, err := json.Marshal(ids)
	require.NoError(t, err)
	body := `{"ids":` + string(idsJSON) + `,"action":"blacklist"}`
	w := do(s, "POST", "/api/nodes/bulk", tok, []byte(body))
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "too many ids")
}

// --- F3: applyNodePatch port range guard -------------------------------------

// TestNodeUpdatePortOutOfRange verifies the F3 fix: PATCHing a node with an
// out-of-range port (99999) leaves the port UNCHANGED rather than storing the
// bogus value. applyNodePatch silently ignores the invalid field, consistent
// with its void contract for other unknown/invalid fields.
func TestNodeUpdatePortOutOfRange(t *testing.T) {
	s, st, _, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	id := model.ProxyID("1.1.1.1", 8080, model.SchemeHTTP)

	// Sanity: the seeded port is 8080.
	before, err := st.Get(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, 8080, before.Port)

	// PATCH with an out-of-range port; the returned node must keep port 8080.
	// (The route is wired as PUT /api/nodes/{id}, not PATCH.)
	patch := `{"port":99999}`
	w := do(s, "PUT", "/api/nodes/"+id, tok, []byte(patch))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var n nodeDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, 8080, n.Port, "out-of-range port must be ignored, not stored")

	// And the persisted record still carries 8080.
	after, err := st.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, 8080, after.Port)
}

// --- handleNodeCreate port range guard ---------------------------------------

// TestNodeCreateRejectsOutOfRangePort verifies the create guard rejects ports
// outside the valid 1-65535 range (upper bound 99999 and lower bound 0) with
// 400, while a valid port (8080) still creates the node (201). This closes the
// asymmetry with applyNodePatch, which already range-guards the port.
func TestNodeCreateRejectsOutOfRangePort(t *testing.T) {
	s, _, _, _ := newServer(t)
	tok := loginOK(t, s)

	// Upper bound: 99999 must be rejected with 400.
	bad := `{"name":"bad-port","protocol":"HTTP","host":"9.9.9.9","port":99999}`
	w := do(s, "POST", "/api/nodes", tok, []byte(bad))
	require.Equal(t, http.StatusBadRequest, w.Code, "out-of-range port 99999 must be rejected; body: %s", w.Body.String())

	// Lower bound: 0 must also be rejected (regression guard).
	zero := `{"name":"zero-port","protocol":"HTTP","host":"9.9.9.9","port":0}`
	w = do(s, "POST", "/api/nodes", tok, []byte(zero))
	require.Equal(t, http.StatusBadRequest, w.Code, "port 0 must be rejected; body: %s", w.Body.String())

	// Valid port: 8080 still creates the node (201).
	good := `{"name":"good-port","protocol":"HTTP","host":"9.9.9.9","port":8080}`
	w = do(s, "POST", "/api/nodes", tok, []byte(good))
	require.Equal(t, http.StatusCreated, w.Code, "valid port 8080 must create; body: %s", w.Body.String())
	var n nodeDTO
	require.NoError(t, json.NewDecoder(w.Body).Decode(&n))
	assert.Equal(t, "good-port", n.Name)
	assert.Equal(t, 8080, n.Port)
}
