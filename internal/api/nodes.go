package api

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// nodeCreateBody is the POST /api/nodes body.
type nodeCreateBody struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Region   string `json:"region"`
	Country  string `json:"country"`
	Enabled  *bool  `json:"enabled"`
	Source   string `json:"source"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// nodeDTO builds a node DTO and overlays the real forward success/failure
// counters from the metrics store (s.metrics may be nil in tests).
func (s *Server) nodeDTO(p model.Proxy) nodeDTO {
	return nodeDTOWithMetrics(p, s.metrics)
}

// handleNodesList returns the paginated, filtered, sorted node list.
func (s *Server) handleNodesList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.Filter{
		Country:   q.Get("country"),
		Scheme:    schemeFromProtocol(q.Get("protocol")),
		Region:    q.Get("region"),
		Status:    q.Get("status"),
		Tier:      q.Get("tier"),
		Search:    q.Get("search"),
		Source:    q.Get("source"),
		Anonymity: q.Get("anonymity"),
	}
	if a := q.Get("alive"); a != "" {
		b, err := parseBool(a)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid alive"))
			return
		}
		f.Alive = &b
	}
	if e := q.Get("enabled"); e != "" {
		b, err := parseBool(e)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid enabled"))
			return
		}
		f.Enabled = &b
	}
	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	sortNodes(ps, q.Get("sort"), q.Get("dir"))

	total := len(ps)
	page, size := parsePage(q.Get("page"), q.Get("size"))
	start := (page - 1) * size
	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}
	pageItems := ps[start:end]
	items := make([]nodeDTO, 0, len(pageItems))
	for _, p := range pageItems {
		items = append(items, s.nodeDTO(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// handleNodeGet returns a single node or 404.
func (s *Server) handleNodeGet(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodeCreate adds a manual node (201).
func (s *Server) handleNodeCreate(w http.ResponseWriter, r *http.Request) {
	var body nodeCreateBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	scheme := schemeFromProtocol(body.Protocol)
	if scheme == "" {
		scheme = model.SchemeHTTP
	}
	if body.Host == "" || body.Port <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("host and port required"))
		return
	}
	p := model.Proxy{
		ID:        model.ProxyID(body.Host, body.Port, scheme),
		Name:      body.Name,
		Host:      body.Host,
		Port:      body.Port,
		Scheme:    scheme,
		Username:  body.Username,
		Password:  body.Password,
		Source:    orDefault(body.Source, "manual"),
		Country:   body.Country,
		Region:    body.Region,
		Enabled:   true,
		Status:    model.StatusPending,
		CreatedAt: s.nowT(),
	}
	if body.Enabled != nil {
		p.Enabled = *body.Enabled
	}
	if p.Region == "" {
		p.Region = geo.RegionOf(p.Country)
	}
	if p.Name == "" {
		p.Name = p.Host + ":" + itoaN(p.Port)
	}
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.nodeDTO(p))
}

// handleNodeUpdate updates a manual node (partial).
func (s *Server) handleNodeUpdate(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	applyNodePatch(&p, body)
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodeDelete removes a node (204).
func (s *Server) handleNodeDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.store.Delete(r.Context(), id); err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	if s.metrics != nil {
		s.metrics.RemoveNode(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleNodeProbe probes a single node live by running the checker on it,
// persisting the updated state, and returning the measured result. When no
// checker is wired (tests / dev without one) it falls back to the last-known
// state so the endpoint still responds.
func (s *Server) handleNodeProbe(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	if s.checker == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"latency": p.LatencyMs,
			"healthy": p.Alive,
			"error":   p.LatestError,
		})
		return
	}
	checked := s.checker.Check(r.Context(), []model.Proxy{p})
	if len(checked) == 1 {
		p = checked[0]
	}
	p.LastCheck = s.nowT()
	p.Status = deriveProbeStatus(p)
	if p.Alive {
		// Preserve LatestError set by the checker on an "alive" node (e.g.
		// vmess grpc/h2 best-effort TCP-dial with an unsupported-transport
		// note). Only a clean full-pass probe has an empty LatestError.
		p.LastSuccessAt = p.LastCheck
		p.SuccessCount++
	} else {
		p.LastFailureAt = p.LastCheck
		p.FailureCount++
	}
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"latency":     p.LatencyMs,
		"healthy":     p.Alive,
		"error":       p.LatestError,
		"country":     p.CountryName,
		"countryCode": p.Country,
		"region":      regionOr(p),
	})
}

// handleNodeBlacklist marks a node blacklisted.
func (s *Server) handleNodeBlacklist(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	p.Status = model.StatusBlacklisted
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodeEnable re-enables a node. Clearing the blacklist here (rather than
// preserving it) is what lets an operator recover a node that was auto- or
// manually blacklisted: an explicit "enable" is an instruction to rejoin the
// pool, so we drop the blacklist marker (status -> "") and, critically, reset
// the metrics fail streak. Without the streak reset the entry listener's
// auto-blacklist would re-blacklist the node on its very next failure, since
// the streak counter survived the enable and is already at/past the threshold.
func (s *Server) handleNodeEnable(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	p.Enabled = true
	p.Status = "" // clear blacklist/disabled so the next probe re-derives.
	if s.metrics != nil {
		s.metrics.ResetFailStreak(p.ID)
	}
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodeDisable disables a node.
func (s *Server) handleNodeDisable(w http.ResponseWriter, r *http.Request) {
	p, err := s.getNode(r)
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	p.Enabled = false
	p.Status = model.StatusDisabled
	if err := s.store.Save(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, s.nodeDTO(p))
}

// handleNodesBulk applies an action to a set of node ids.
func (s *Server) handleNodesBulk(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs    []string `json:"ids"`
		Action string   `json:"action"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	affected := 0
	for _, id := range body.IDs {
		switch body.Action {
		case "remove":
			if err := s.store.Delete(r.Context(), id); err == nil {
				affected++
			}
		case "blacklist", "enable", "disable":
			p, err := s.store.Get(r.Context(), id)
			if err != nil {
				continue
			}
			switch body.Action {
			case "blacklist":
				p.Status = model.StatusBlacklisted
			case "enable":
				p.Enabled = true
				p.Status = "" // clear blacklist/disabled so the next probe re-derives.
				if s.metrics != nil {
					s.metrics.ResetFailStreak(p.ID)
				}
			case "disable":
				p.Enabled = false
				p.Status = model.StatusDisabled
			}
			if err := s.store.Save(r.Context(), p); err != nil {
				continue
			}
			affected++
		case "probe":
			p, err := s.store.Get(r.Context(), id)
			if err != nil {
				continue
			}
			if s.checker != nil {
				checked := s.checker.Check(r.Context(), []model.Proxy{p})
				if len(checked) == 1 {
					p = checked[0]
				}
				p.LastCheck = s.nowT()
				p.Status = deriveProbeStatus(p)
				if p.Alive {
					// Preserve LatestError set by the checker on an "alive"
					// node (e.g. unsupported-transport note).
					p.LastSuccessAt = p.LastCheck
					p.SuccessCount++
				} else {
					p.LastFailureAt = p.LastCheck
					p.FailureCount++
				}
				if err := s.store.Save(r.Context(), p); err != nil {
					continue
				}
			}
			affected++
		default:
			writeError(w, http.StatusBadRequest, errors.New("unknown action"))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"affected": affected})
}

// deriveProbeStatus returns the lifecycle status for a freshly-probed node,
// preserving explicit blacklist/disable markers. Mirrors scheduler.deriveStatus
// without the "pending" carve-out (a probe is an explicit check).
func deriveProbeStatus(p model.Proxy) model.NodeStatus {
	switch p.Status {
	case model.StatusBlacklisted, model.StatusDisabled:
		return p.Status
	}
	if !p.Alive {
		return model.StatusUnavailable
	}
	return model.StatusHealthy
}

// handleNodesRegions returns the contract region list.
func (s *Server) handleNodesRegions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, geo.Regions)
}

// --- helpers ---------------------------------------------------------------

// getNode fetches the node by :id URL param.
func (s *Server) getNode(r *http.Request) (model.Proxy, error) {
	id := chi.URLParam(r, "id")
	return s.store.Get(r.Context(), id)
}

// statusForErr maps a store error to an HTTP status.
func statusForErr(err error) int {
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// schemeFromProtocol maps a contract protocol label to the model scheme.
func schemeFromProtocol(p string) string {
	switch strings.ToLower(p) {
	case "":
		return ""
	case "http":
		return model.SchemeHTTP
	case "https":
		return model.SchemeHTTPS
	case "socks5":
		return model.SchemeSocks5
	case "socks4":
		return model.SchemeSocks4
	case "ss":
		return model.SchemeSS
	case "vmess":
		return model.SchemeVMess
	case "trojan":
		return model.SchemeTrojan
	case "vless":
		return model.SchemeVLESS
	case "tuic":
		return model.SchemeTUIC
	case "hysteria2", "hy2":
		return model.SchemeHysteria2
	case "anytls":
		return model.SchemeAnyTLS
	}
	return ""
}

// sortNodes sorts the slice per the sort/dir query params.
func sortNodes(ps []model.Proxy, sortKey, dir string) {
	asc := !strings.EqualFold(dir, "desc")
	less := func(i, j int) bool {
		a, b := ps[i], ps[j]
		var less bool
		switch sortKey {
		case "name":
			less = a.DisplayName() < b.DisplayName()
		case "status":
			less = string(a.CurrentStatus()) < string(b.CurrentStatus())
		case "latency":
			less = a.LatencyMs < b.LatencyMs
		case "successRate":
			less = a.SuccessRate() < b.SuccessRate()
		case "country":
			less = a.Country < b.Country
		default:
			less = a.ID < b.ID
		}
		return less
	}
	sort.SliceStable(ps, less)
	if !asc {
		for i, j := 0, len(ps)-1; i < j; i, j = i+1, j-1 {
			ps[i], ps[j] = ps[j], ps[i]
		}
	}
}

// applyNodePatch merges a partial JSON patch into the proxy.
func applyNodePatch(p *model.Proxy, body map[string]any) {
	if v, ok := body["name"].(string); ok {
		p.Name = v
	}
	if v, ok := body["host"].(string); ok {
		p.Host = v
	}
	if v, ok := body["port"].(float64); ok {
		p.Port = int(v)
	}
	if v, ok := body["protocol"].(string); ok {
		if s := schemeFromProtocol(v); s != "" {
			p.Scheme = s
		}
	}
	if v, ok := body["country"].(string); ok {
		p.Country = v
		p.Region = geo.RegionOf(v)
	}
	if v, ok := body["region"].(string); ok {
		p.Region = v
	}
	if v, ok := body["enabled"].(bool); ok {
		p.Enabled = v
	}
	if v, ok := body["username"].(string); ok {
		p.Username = v
	}
	if v, ok := body["password"].(string); ok {
		p.Password = v
	}
}

// orDefault returns s when non-empty, else def.
func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// itoaN is a tiny int->string helper.
func itoaN(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
