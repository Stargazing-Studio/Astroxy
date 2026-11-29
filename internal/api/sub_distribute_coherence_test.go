package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/entry"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestSelectDistinctRoundRobinIsTopN covers the R25 regression: driving the
// stateful roundRobinSelector over a shrinking candidate slice skipped entries
// (cursor advanced while the list shrank). Round-robin must be the documented
// deterministic top-N, i.e. the first count entries in store order.
func TestSelectDistinctRoundRobinIsTopN(t *testing.T) {
	cands := []model.Proxy{
		{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"},
	}
	got := selectDistinct(entry.StrategyRoundRobin, cands, 2)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"a", "b"}, idsOf(got))

	// count=1 is the first entry; count beyond the pool returns the whole pool.
	assert.Equal(t, []string{"a"}, idsOf(selectDistinct(entry.StrategyRoundRobin, cands, 1)))
	assert.Equal(t, []string{"a", "b", "c", "d"}, idsOf(selectDistinct(entry.StrategyRoundRobin, cands, 9)))

	// The order-ignoring strategies still select without replacement, so a small
	// pool never under-fills.
	got = selectDistinct(entry.StrategyLeastLatency, cands, 2)
	assert.Len(t, got, 2)
	assert.NotEqual(t, got[0].ID, got[1].ID)
}

func idsOf(ps []model.Proxy) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

// TestSubEnabledFalseIncludesDisabled covers the R24 coherence fix: enabled=false
// is a "don't filter" toggle (include disabled nodes), not "select only disabled
// nodes" — the latter was emptied by the default lifecycle exclusion.
func TestSubEnabledFalseIncludesDisabled(t *testing.T) {
	s, st, _, _ := newServer(t)
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "on", Host: "192.0.2.60", Port: 8080, Scheme: model.SchemeHTTP, Alive: true, Enabled: true, Status: model.StatusHealthy, LastCheck: time.Now()},
		{ID: "off", Host: "192.0.2.61", Port: 8080, Scheme: model.SchemeHTTP, Alive: true, Enabled: false, Status: model.StatusHealthy, LastCheck: time.Now()},
	}))

	w := do(s, "GET", "/api/sub?format=plain&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 1, "disabled node must be excluded by default")

	w = do(s, "GET", "/api/sub?format=plain&enabled=false&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 2, "enabled=false must include disabled nodes")

	// Clash must agree with the filter: enabled=false also turns off the
	// renderer's OnlyActive guard.
	w = do(s, "GET", "/api/sub?format=clash&enabled=false&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 2, strings.Count(w.Body.String(), "server: 192.0.2.6"))
}

// TestSubAliveFalseCountsMatchClashBody covers the other half of R24:
// alive=false must stop the Clash renderer dropping dead nodes, so the
// subscription-userinfo totals describe the emitted body.
func TestSubAliveFalseCountsMatchClashBody(t *testing.T) {
	s, st, _, _ := newServer(t)
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "up", Host: "192.0.2.70", Port: 8080, Scheme: model.SchemeHTTP, Alive: true, Enabled: true, Status: model.StatusHealthy, UploadTotal: 0, LastCheck: time.Now()},
		{ID: "down", Host: "192.0.2.71", Port: 8080, Scheme: model.SchemeHTTP, Alive: false, Enabled: true, Status: model.StatusUnavailable, UploadTotal: 500, LastCheck: time.Now()},
	}))

	w := do(s, "GET", "/api/sub?format=clash&alive=false&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "2", w.Header().Get("X-Astroxy-Node-Count"))
	assert.Equal(t, 2, strings.Count(w.Body.String(), "server: 192.0.2.7"), "alive=false clash body must include dead nodes")
	assert.Empty(t, w.Header().Get("subscription-userinfo"), "node totals are not a client allowance")

	// Default still drops the dead node from both body and counts.
	w = do(s, "GET", "/api/sub?format=clash&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, strings.Count(w.Body.String(), "server: 192.0.2.7"))
	assert.Empty(t, w.Header().Get("subscription-userinfo"), "node totals are not a client allowance")
}

// TestClashCountsMatchBodyForSocks4 covers R26: the Clash renderer has no
// socks4 representation, so socks4 nodes must not be counted in
// X-Astroxy-Node-Count on the clash path.
func TestClashCountsMatchBodyForSocks4(t *testing.T) {
	s, st, _, _ := newServer(t)
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "h", Host: "192.0.2.80", Port: 8080, Scheme: model.SchemeHTTP, Alive: true, Enabled: true, Status: model.StatusHealthy, UploadTotal: 7, LastCheck: time.Now()},
		{ID: "s4", Host: "192.0.2.81", Port: 1080, Scheme: model.SchemeSocks4, Alive: true, Enabled: true, Status: model.StatusHealthy, UploadTotal: 999, LastCheck: time.Now()},
	}))

	w := do(s, "GET", "/api/sub?format=clash&token="+testSubToken, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "1", w.Header().Get("X-Astroxy-Node-Count"))
	assert.Equal(t, 1, strings.Count(w.Body.String(), "server: "), "socks4 must not appear in the clash body")
	assert.Empty(t, w.Header().Get("subscription-userinfo"), "node totals are not a client allowance")
}

// TestDistributeExcludesUnrenderableSocks4 covers the distribute side of R26:
// the candidate filter must not select or count a node the renderer drops.
func TestDistributeExcludesUnrenderableSocks4(t *testing.T) {
	s, st, _, a := newServer(t)
	s.cfg.Mode = "distributor"
	require.NoError(t, st.BulkSave(context.Background(), []model.Proxy{
		{ID: "h", Host: "192.0.2.90", Port: 8080, Scheme: model.SchemeHTTP, Alive: true, Enabled: true, Status: model.StatusHealthy, UploadTotal: 3, LastCheck: time.Now()},
		{ID: "s4", Host: "192.0.2.91", Port: 1080, Scheme: model.SchemeSocks4, Alive: true, Enabled: true, Status: model.StatusHealthy, LastCheck: time.Now()},
	}))
	tok, _ := issueTestSession(t, s, a, "coherence", "admin")

	w := do(s, "GET", "/api/distribute?format=json&count=10", tok)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var got distributeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, 1, got.Total, "socks4 must not be counted as available")
	require.Len(t, got.Nodes, 1)
	assert.Equal(t, "h", got.Nodes[0].ID)

	w = do(s, "GET", "/api/distribute?format=clash&count=10", tok)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, 1, strings.Count(w.Body.String(), "server: 192.0.2.9"))
	assert.Empty(t, w.Header().Get("subscription-userinfo"), "node totals are not a client allowance")
}
