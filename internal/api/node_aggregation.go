package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
)

func (s *Server) handleNodeAggregation(w http.ResponseWriter, r *http.Request) {
	by := r.URL.Query().Get("by")
	if by != "exit" && by != "network" && by != "asn" {
		writeError(w, 400, errExitSelection)
		return
	}
	f, err := parseNodeFilter(r.URL.Query())
	if err != nil {
		writeError(w, 400, err)
		return
	}
	nodes, err := s.listNodeSelection(r, f)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	type row struct {
		Key         string         `json:"key"`
		Nodes       int            `json:"nodes"`
		Healthy     int            `json:"healthy"`
		UniqueExits int            `json:"uniqueExits"`
		Sources     map[string]int `json:"sources"`
		Types       map[string]int `json:"types"`
		exits       map[string]bool
	}
	groups := map[string]*row{}
	for _, p := range nodes {
		key := "unknown"
		ip, err := netip.ParseAddr(p.EgressIP)
		known := err == nil && ip.IsValid() && !ip.IsUnspecified()
		if known {
			ip = ip.Unmap()
		}
		switch by {
		case "exit":
			if known {
				key = ip.String()
			}
		case "network":
			if known {
				bits := 64
				if ip.Is4() {
					bits = 24
				}
				key = netip.PrefixFrom(ip, bits).Masked().String()
			}
		case "asn":
			if known && p.ASN > 0 {
				key = "AS" + strconv.Itoa(p.ASN)
			}
		}
		g := groups[key]
		if g == nil {
			g = &row{Key: key, Sources: map[string]int{}, Types: map[string]int{}, exits: map[string]bool{}}
			groups[key] = g
		}
		g.Nodes++
		if p.Enabled && p.CurrentStatus() == model.StatusHealthy && p.HealthFresh(s.nowT()) {
			g.Healthy++
		}
		if known {
			g.exits[ip.String()] = true
		}
		g.Sources[p.Source]++
		kind := p.IPQualityType
		if kind == "" {
			kind = "unknown"
		}
		g.Types[kind]++
	}
	rows := make([]row, 0, len(groups))
	for _, g := range groups {
		g.UniqueExits = len(g.exits)
		rows = append(rows, *g)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Nodes != rows[j].Nodes {
			return rows[i].Nodes > rows[j].Nodes
		}
		return rows[i].Key < rows[j].Key
	})
	page, size := parsePage(r.URL.Query().Get("page"), r.URL.Query().Get("size"))
	start := len(rows)
	if page-1 <= len(rows)/size {
		start = min((page-1)*size, len(rows))
	}
	end := min(start+size, len(rows))
	writeJSON(w, 200, map[string]any{"items": rows[start:end], "total": len(rows), "nodeTotal": len(nodes)})
}
