package api

import (
	"errors"
	"net/url"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/probe"
)

func probeResultMatches(row probe.Result, q url.Values) bool {
	return (q.Get("source_ip") == "" || row.SourceIP == q.Get("source_ip")) &&
		(q.Get("state") == "" || row.State == q.Get("state")) &&
		(q.Get("node_id") == "" || row.NodeID == q.Get("node_id")) &&
		(q.Get("search") == "" || strings.Contains(strings.ToLower(row.Name), strings.ToLower(q.Get("search"))))
}

func filterProbeMatrix(rows []probe.MatrixRow, agents []probe.Agent, q url.Values) ([]probe.MatrixRow, error) {
	known := map[string]bool{}
	for _, a := range agents {
		known[a.ID] = true
	}
	states := map[string]bool{"": true, "healthy": true, "unavailable": true, "pending": true, "stale": true, "skipped": true}
	for _, suffix := range []string{"a", "b"} {
		id, state := q.Get("agent_"+suffix), q.Get("state_"+suffix)
		if id != "" && !known[id] {
			return nil, errors.New("selected probe no longer exists")
		}
		if !states[state] {
			return nil, errors.New("invalid probe result state")
		}
		if id == "" && (state != "" || q.Get("source_ip_"+suffix) != "") {
			return nil, errors.New("select a probe before filtering its result")
		}
	}
	if q.Get("agent_a") != "" && q.Get("agent_a") == q.Get("agent_b") {
		return nil, errors.New("select two different probes")
	}
	if q.Get("comparable") != "" && q.Get("comparable") != "true" && q.Get("comparable") != "false" {
		return nil, errors.New("comparable must be true or false")
	}
	out := []probe.MatrixRow{}
	for _, row := range rows {
		if q.Get("node_id") != "" && row.NodeID != q.Get("node_id") || q.Get("search") != "" && !strings.Contains(strings.ToLower(row.Name), strings.ToLower(q.Get("search"))) {
			continue
		}
		match := true
		for _, suffix := range []string{"a", "b"} {
			id := q.Get("agent_" + suffix)
			if id == "" {
				continue
			}
			r, found := row.Results[id]
			if !found {
				r.State = "pending"
			}
			if state := q.Get("state_" + suffix); state != "" && state != r.State {
				match = false
			}
			if ip := q.Get("source_ip_" + suffix); ip != "" && ip != r.SourceIP {
				match = false
			}
		}
		if q.Get("comparable") == "true" {
			a, okA := row.Results[q.Get("agent_a")]
			b, okB := row.Results[q.Get("agent_b")]
			if !okA || !okB || !a.Parameters.Equivalent(b.Parameters) {
				match = false
			}
		}
		if match {
			out = append(out, row)
		}
	}
	return out, nil
}
