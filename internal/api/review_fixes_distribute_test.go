package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// TestReviewSubscriptionExcludesDisabledAndBlacklisted (R24): default
// subscription output must drop disabled/blacklisted nodes, matching the
// /api/distribute product semantics.
func TestReviewSubscriptionExcludesDisabledAndBlacklisted(t *testing.T) {
	s, st, _, _ := newServer(t)
	for _, state := range []model.NodeStatus{model.StatusDisabled, model.StatusBlacklisted} {
		p := model.Proxy{ID: string(state), Name: string(state), Host: "192.0.2.1", Port: 8080, Scheme: "http", Alive: true, LastCheck: time.Now(), Enabled: state != model.StatusDisabled, Status: state}
		require.NoError(t, st.Save(context.Background(), p))
	}
	w := do(s, "GET", "/api/sub?format=plain&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Empty(t, strings.TrimSpace(w.Body.String()), "disabled/blacklisted endpoints remain in subscriptions")
}

// TestReviewDistributeCountMustSelectDistinctNodes (R25): count=2 against two
// candidates must return two distinct nodes.
func TestReviewDistributeCountMustSelectDistinctNodes(t *testing.T) {
	s, st, _, a := newServer(t)
	seed(t, st)
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "GET", "/api/distribute?count=2&strategy=least-latency", tok)
	require.Equal(t, 200, w.Code)
	var got distributeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, 2, got.Total)
	assert.Len(t, got.Nodes, 2, "count=2 against two candidates returned one")
}

// TestReviewDistributeMustIncludeClientSupportedVLESS (R26): a distributor must
// export a valid vless node to external clients even though Astroxy's own entry
// cannot forward it.
func TestReviewDistributeMustIncludeClientSupportedVLESS(t *testing.T) {
	s, st, _, a := newServer(t)
	p := model.Proxy{ID: "review-vless", Host: "192.0.2.1", Port: 443, Scheme: "vless", Username: "00000000-0000-0000-0000-000000000001", Enabled: true, Alive: true, LastCheck: time.Now()}
	require.NoError(t, st.Save(context.Background(), p))
	s.cfg.Mode = "distributor"
	tok, _ := issueTestSession(t, s, a, "review", "admin")
	w := do(s, "GET", "/api/distribute?format=plain", tok)
	require.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), "vless://", "external-client distribution used entry forwardability filter")
}

// TestReviewSubscriptionIncludeInactiveOptIn (R24): the escape hatch is
// explicit opt-in and restores the disabled/blacklisted nodes in both the
// plain and clash renderers, so the default exclusion is not a dead end.
func TestReviewSubscriptionIncludeInactiveOptIn(t *testing.T) {
	s, st, _, _ := newServer(t)
	for _, state := range []model.NodeStatus{model.StatusDisabled, model.StatusBlacklisted} {
		p := model.Proxy{ID: string(state), Name: string(state), Host: "192.0.2.1", Port: 8080, Scheme: "http", Alive: true, LastCheck: time.Now(), Enabled: state != model.StatusDisabled, Status: state}
		require.NoError(t, st.Save(context.Background(), p))
	}
	w := do(s, "GET", "/api/sub?format=plain&include_inactive=true&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Len(t, nonEmptyLines(w.Body.String()), 2, "include_inactive must restore lifecycle-excluded nodes")

	w = do(s, "GET", "/api/sub?format=clash&include_inactive=true&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Equal(t, 2, strings.Count(w.Body.String(), "server: 192.0.2.1"), "clash renderer must honor include_inactive")

	// Default (no flag) still excludes them from clash too.
	w = do(s, "GET", "/api/sub?format=clash&token="+testSubToken, "")
	require.Equal(t, 200, w.Code)
	assert.Equal(t, 0, strings.Count(w.Body.String(), "server: 192.0.2.1"), "clash default must exclude lifecycle-excluded nodes")
}
