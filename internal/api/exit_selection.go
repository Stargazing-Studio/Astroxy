package api

import (
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

var errExitSelection = errors.New("unique_exit_ip must be a boolean; unknown_exit_ip must be exclude or include and requires unique_exit_ip=true")

func exitSelection(q url.Values) (unique, includeUnknown bool, err error) {
	if raw := q.Get("unique_exit_ip"); raw != "" {
		unique, err = parseBool(raw)
		if err != nil {
			return false, false, errExitSelection
		}
	}
	if unknown := q.Get("unknown_exit_ip"); unknown != "" {
		if !unique || unknown != "exclude" && unknown != "include" {
			return false, false, errExitSelection
		}
		includeUnknown = unknown == "include"
	}
	return
}

func exitKey(p model.Proxy) string {
	ip, err := netip.ParseAddr(p.EgressIP)
	if err != nil || ip.Zone() != "" || ip.IsUnspecified() {
		return ""
	}
	return ip.Unmap().String()
}

func distinctExits(nodes []model.Proxy, includeUnknown bool) []model.Proxy {
	seen := map[string]bool{}
	out := make([]model.Proxy, 0, len(nodes))
	for _, p := range nodes {
		key := exitKey(p)
		if key == "" {
			if includeUnknown {
				out = append(out, p)
			}
			continue
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	return out
}

func exitCounts(nodes []model.Proxy) (known, unknown int) {
	seen := map[string]bool{}
	for _, p := range nodes {
		if key := exitKey(p); key != "" {
			seen[key] = true
		} else {
			unknown++
		}
	}
	return len(seen), unknown
}

func selectionHeaders(w http.ResponseWriter, nodes []model.Proxy, candidates int) {
	known, unknown := exitCounts(nodes)
	w.Header().Set("X-Astroxy-Candidate-Count", strconv.Itoa(candidates))
	w.Header().Set("X-Astroxy-Node-Count", strconv.Itoa(len(nodes)))
	w.Header().Set("X-Astroxy-Unique-Exit-IPs", strconv.Itoa(known))
	w.Header().Set("X-Astroxy-Unknown-Exit-IPs", strconv.Itoa(unknown))
}
