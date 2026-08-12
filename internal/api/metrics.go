// This file implements the /api/metrics endpoint: a thin handler that gathers
// the live node/source counts from the store and hands them to the metrics
// package's PrometheusText renderer. The endpoint is public (no auth), like
// /api/health: scrapers carry no session cookie and the exposed data is
// read-only counts + durations with no sensitive fields.
package api

import (
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// This file implements the /api/metrics endpoint: a thin handler that gathers
// the live node/source counts from the store and hands them to the metrics
// package's PrometheusText renderer. The endpoint is public (no auth), like
// /api/health: scrapers carry no session cookie and the exposed data is
// read-only counts + durations with no sensitive fields. Node counts are
// derived here (not cached on the Metrics struct) so a scrape always reflects
// the current store state without the metrics package needing a store
// reference.

// handleMetrics renders the Prometheus exposition. Public (no auth).
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.metrics == nil {
		w.Header().Set("content-type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("# astroxy_up 0\n# TYPE astroxy_up gauge\nastroxy_up 0\n"))
		return
	}

	counts, sources := s.gatherPromInputs(r)
	active := s.aggregateActiveConnections()

	text := s.metrics.PrometheusText(counts, sources, active)
	w.Header().Set("content-type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(text))
}

// gatherPromInputs reads the store once to compute the node-by-status counts
// and the source list for the Prometheus exposition. It mirrors the counting
// logic in handleStats so the two endpoints agree on the numbers.
func (s *Server) gatherPromInputs(r *http.Request) (metrics.NodeCounts, []metrics.SourceStatus) {
	counts := metrics.NodeCounts{}
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err == nil {
		for _, p := range ps {
			switch model.NodeStatus(p.CurrentStatus()) {
			case model.StatusHealthy:
				counts.Healthy++
			case model.StatusUnavailable:
				counts.Unavailable++
			case model.StatusBlacklisted:
				counts.Blacklisted++
			case model.StatusDisabled:
				counts.Disabled++
			case model.StatusPending:
				counts.Pending++
			}
		}
	}

	var sources []metrics.SourceStatus
	if srcs, err := s.store.ListSources(r.Context()); err == nil {
		for _, src := range srcs {
			sources = append(sources, metrics.SourceStatus{
				Name:    src.Name,
				Enabled: src.Enabled,
				Error:   src.LastError,
			})
		}
	}
	return counts, sources
}

// aggregateActiveConnections sums the live connection counts across all nodes
// known to the metrics store. The entry listener calls IncActive/DecActive per
// node, so the per-node active counter reflects current live forwards.
func (s *Server) aggregateActiveConnections() int64 {
	if s.metrics == nil {
		return 0
	}
	var sum int64
	for _, snap := range s.metrics.AllSnapshots() {
		sum += snap.Active
	}
	return sum
}
