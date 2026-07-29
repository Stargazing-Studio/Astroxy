// Package api implements the HTTP REST + WebSocket API for the proxy pool
// using chi v5 routing and the coder/websocket library. It wires the store,
// scheduler, clash generator and config together behind a single router that
// also serves the embedded SPA.
//
// All endpoints are mounted under /api. The SPA is served at / and any
// non-/api path falls back to index.html (SPA history mode).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/proxypool/proxypool/internal/clash"
	"github.com/proxypool/proxypool/internal/config"
	"github.com/proxypool/proxypool/internal/model"
	"github.com/proxypool/proxypool/internal/scheduler"
	"github.com/proxypool/proxypool/internal/store"
)

// proxyDTO is the JSON shape consumed by the frontend (web/src/types.ts). Field
// names and omitempty handling match the TypeScript Proxy interface exactly.
type proxyDTO struct {
	ID          string   `json:"id,omitempty"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Scheme      string   `json:"scheme"`
	Country     string   `json:"country,omitempty"`
	CountryName string   `json:"country_name,omitempty"`
	Alive       bool     `json:"alive,omitempty"`
	LatencyMs   int      `json:"latency_ms,omitempty"`
	SpeedKBps   float64  `json:"speed_kbps,omitempty"`
	Anonymity   string   `json:"anonymity,omitempty"`
	LastCheck   string   `json:"last_check,omitempty"`
	LastSeen    string   `json:"last_seen,omitempty"`
	Source      string   `json:"source,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Username    string   `json:"username,omitempty"`
	Password    string   `json:"password,omitempty"`
}

// toDTO converts a model.Proxy to its JSON DTO.
func toDTO(p model.Proxy) proxyDTO {
	return proxyDTO{
		ID:          p.ID,
		Host:        p.Host,
		Port:        p.Port,
		Scheme:      p.Scheme,
		Country:     p.Country,
		CountryName: p.CountryName,
		Alive:       p.Alive,
		LatencyMs:   p.LatencyMs,
		SpeedKBps:   p.SpeedKBps,
		Anonymity:   p.Anonymity,
		LastCheck:   formatTime(p.LastCheck),
		LastSeen:    formatTime(p.LastSeen),
		Source:      p.Source,
		Tags:        p.Tags,
		Username:    p.Username,
		Password:    p.Password,
	}
}

// formatTime returns an RFC3339 string or "" for the zero time.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// statsDTO matches the frontend Stats interface.
type statsDTO struct {
	Total     int            `json:"total"`
	Alive     int            `json:"alive"`
	ByCountry map[string]int `json:"by_country"`
	ByTier    map[string]int `json:"by_tier"`
	ByScheme  map[string]int `json:"by_scheme"`
}

// groupDTO matches the frontend Group interface.
type groupDTO struct {
	Country string `json:"country"`
	Tier    string `json:"tier"`
	Count   int    `json:"count"`
}

// checkRespDTO matches CheckResponse.
type checkRespDTO struct {
	JobID string `json:"job_id"`
}

// Scheduler is the subset of the scheduler the API needs. Using an interface
// lets tests inject a fake without pulling the real scheduler's dependencies.
type Scheduler interface {
	TriggerCheck(ctx context.Context) (string, error)
	Subscribe() chan scheduler.Event
	Unsubscribe(ch chan scheduler.Event)
}

// Server is the HTTP API server. It holds references to its dependencies and a
// mutex-guarded config that PUT /api/config can update.
type Server struct {
	store        store.Store
	scheduler    Scheduler
	clashOpts    clash.Options
	cfg          *config.Config
	cfgPath      string
	cfgMu        sync.RWMutex
	onConfigSave func(*config.Config) error
}

// Option configures a Server.
type Option func(*Server)

// WithClashOptions sets defaults for the generated Clash subscription.
func WithClashOptions(o clash.Options) Option { return func(s *Server) { s.clashOpts = o } }

// WithConfigSaveHook registers a callback invoked after a successful config
// PUT. It lets main apply the new config to the running app (e.g. restart the
// scheduler). Returning an error surfaces a 500 to the client.
func WithConfigSaveHook(f func(*config.Config) error) Option {
	return func(s *Server) { s.onConfigSave = f }
}

// New constructs a Server. cfgPath is where PUT /api/config persists.
func New(st store.Store, sched Scheduler, cfg *config.Config, cfgPath string, opts ...Option) *Server {
	s := &Server{store: st, scheduler: sched, cfg: cfg, cfgPath: cfgPath}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Router builds the chi router with all middleware and the /api routes. The
// SPA fallback is NOT mounted here; callers compose it via MountSPA. This
// keeps the router reusable for both API-only and full-stack deployments.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	s.mountAPI(r)
	return r
}

// APIRouter is an alias for Router that returns the chi router exposing the
// /api routes only. It is the handle main.go mounts under "/".
func (s *Server) APIRouter() http.Handler { return s.Router() }

// mountAPI wires middleware and the /api routes onto r.
func (s *Server) mountAPI(r chi.Router) {
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(requestLogger)
	r.Use(middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"*"},
		AllowCredentials: false,
		MaxAge:           300,
	}))

	r.Route("/api", func(r chi.Router) {
		r.Get("/stats", s.handleStats)
		r.Get("/proxies", s.handleProxies)
		r.Get("/proxies/{id}", s.handleProxy)
		r.Post("/check", s.handleCheck)
		r.Get("/groups", s.handleGroups)
		r.Get("/sub", s.handleSub)
		r.Get("/config", s.handleGetConfig)
		r.Put("/config", s.handlePutConfig)
		r.Get("/ws", s.handleWS)
	})
}

// requestLogger is a minimal access logger; it skips the noisy WS upgrade path.
func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if !strings.HasPrefix(r.URL.Path, "/api/ws") {
			fmt.Printf("%s %s %d %s\n", r.Method, r.URL.Path, ww.Status(), time.Since(start))
		}
	})
}

// --- /api/stats ------------------------------------------------------------

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	stats := statsDTO{
		ByCountry: map[string]int{},
		ByTier:    map[string]int{},
		ByScheme:  map[string]int{},
	}
	for _, p := range ps {
		stats.Total++
		if p.Alive {
			stats.Alive++
		}
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		stats.ByCountry[c]++
		stats.ByTier[model.SpeedTier(p.LatencyMs)]++
		stats.ByScheme[p.Scheme]++
	}
	writeJSON(w, http.StatusOK, stats)
}

// --- /api/proxies ----------------------------------------------------------

func (s *Server) handleProxies(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.Filter{
		Country: q.Get("country"),
		Scheme:  q.Get("scheme"),
	}
	if a := q.Get("alive"); a != "" {
		b, err := parseBool(a)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid alive: %s", a))
			return
		}
		f.Alive = &b
	}
	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	// Text search across host/country/scheme/source.
	if kw := strings.ToLower(strings.TrimSpace(q.Get("q"))); kw != "" {
		filtered := ps[:0]
		for _, p := range ps {
			if strings.Contains(strings.ToLower(p.Host), kw) ||
				strings.Contains(strings.ToLower(p.Country), kw) ||
				strings.Contains(strings.ToLower(p.Scheme), kw) ||
				strings.Contains(strings.ToLower(p.Source), kw) {
				filtered = append(filtered, p)
			}
		}
		ps = filtered
	}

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

	items := make([]proxyDTO, 0, len(pageItems))
	for _, p := range pageItems {
		items = append(items, toDTO(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// --- /api/proxies/:id ------------------------------------------------------

func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := s.store.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, fmt.Errorf("proxy not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, toDTO(p))
}

// --- /api/check ------------------------------------------------------------

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	id, err := s.scheduler.TriggerCheck(r.Context())
	if err != nil && !errors.Is(err, scheduler.ErrAlreadyRunning) {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, checkRespDTO{JobID: id})
}

// --- /api/groups -----------------------------------------------------------

func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.List(r.Context(), store.Filter{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	counts := map[groupKey]int{}
	for _, p := range ps {
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		counts[groupKey{c, model.SpeedTier(p.LatencyMs)}]++
	}
	keys := make([]groupKey, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	// Sort by country then tier for determinism.
	sortGroupKeys(keys)
	out := make([]groupDTO, 0, len(keys))
	for _, k := range keys {
		out = append(out, groupDTO{Country: k.country, Tier: k.tier, Count: counts[k]})
	}
	writeJSON(w, http.StatusOK, out)
}

// groupKey is the composite key used by /api/groups.
type groupKey struct{ country, tier string }

// sortGroupKeys sorts by country then tier.
func sortGroupKeys(keys []groupKey) {
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0; j-- {
			a, b := keys[j-1], keys[j]
			if a.country < b.country || (a.country == b.country && a.tier < b.tier) {
				break
			}
			keys[j-1], keys[j] = b, a
		}
	}
}

// --- /api/sub --------------------------------------------------------------

func (s *Server) handleSub(w http.ResponseWriter, r *http.Request) {
	f := store.Filter{Alive: boolPtr(true)}
	// Only alive proxies make sense in a subscription; allow override via
	// ?alive=false if a caller wants the dead ones too.
	if a := r.URL.Query().Get("alive"); a == "false" {
		f.Alive = nil
	}
	group := r.URL.Query().Get("group")
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "clash"
	}

	ps, err := s.store.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Optional group filter narrows by country or tier label.
	if group != "" {
		ps = filterByGroup(ps, group)
	}

	switch format {
	case "clash":
		opts := s.clashOpts
		opts.Name = "ProxyPool"
		out, err := clash.Generate(ps, opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("content-type", "text/yaml; charset=utf-8")
		w.Header().Set("content-disposition", `attachment; filename="proxypool.yaml"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	case "plain":
		w.Header().Set("content-type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		for _, p := range ps {
			fmt.Fprintf(w, "%s://%s:%d\n", p.Scheme, p.Host, p.Port)
		}
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("unknown format %q", format))
	}
}

// filterByGroup narrows the proxy list to a single group label, where group may
// be a country code (e.g. "US"), "country-US", or a tier label ("tier-fast").
func filterByGroup(ps []model.Proxy, group string) []model.Proxy {
	var out []model.Proxy
	target := strings.TrimPrefix(group, "country-")
	target = strings.TrimPrefix(target, "tier-")
	for _, p := range ps {
		c := p.Country
		if c == "" {
			c = "unknown"
		}
		if strings.EqualFold(c, target) || model.SpeedTier(p.LatencyMs) == target {
			out = append(out, p)
		}
	}
	return out
}

// --- /api/config -----------------------------------------------------------

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	cfg := *s.cfg
	s.cfgMu.RUnlock()
	writeJSON(w, http.StatusOK, configToDTO(&cfg))
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var body config.Config
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid json: %w", err))
		return
	}
	body.ApplyDefaults()
	if err := body.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	// Persist to the configured config file path as YAML.
	data, err := yamlMarshal(&body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := writeFile(s.cfgPath, data); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	s.cfgMu.Lock()
	*s.cfg = body
	s.cfgMu.Unlock()

	if s.onConfigSave != nil {
		if err := s.onConfigSave(&body); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, configToDTO(&body))
}

// --- /api/ws ---------------------------------------------------------------

// handleWS upgrades the connection and streams scheduler progress events to
// the client as JSON until the connection closes.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Allow any origin for dev convenience.
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer c.CloseNow()

	// CloseRead runs a background reader so the connection honours client
	// close frames; it returns the context that's cancelled when the
	// connection ends.
	ctx := c.CloseRead(r.Context())
	sub := s.scheduler.Subscribe()
	defer s.scheduler.Unsubscribe(sub)

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub:
			if !ok {
				return
			}
			msg := map[string]any{
				"type":  ev.Type,
				"done":  ev.Done,
				"total": ev.Total,
				"alive": ev.Alive,
			}
			if ev.JobID != "" {
				msg["job_id"] = ev.JobID
			}
			if ev.Err != "" {
				msg["err"] = ev.Err
			}
			b, _ := json.Marshal(msg)
			if err := c.Write(ctx, websocket.MessageText, b); err != nil {
				return
			}
		}
	}
}

// --- helpers ---------------------------------------------------------------

// writeJSON encodes v as JSON with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes a JSON error envelope.
func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// parseBool parses the loose truthy/falsy values used in query strings.
func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "y", "on":
		return true, nil
	case "0", "false", "no", "n", "off":
		return false, nil
	}
	return strconv.ParseBool(s)
}

// parsePage returns (page, size) clamped to valid bounds.
func parsePage(pageStr, sizeStr string) (int, int) {
	page, _ := strconv.Atoi(pageStr)
	if page <= 0 {
		page = 1
	}
	size, _ := strconv.Atoi(sizeStr)
	if size <= 0 {
		size = 50
	}
	if size > 500 {
		size = 500
	}
	return page, size
}

// boolPtr returns a pointer to b.
func boolPtr(b bool) *bool { return &b }

// writeFile is a small indirection so tests can replace persistence.
var writeFile = func(path string, data []byte) error {
	return defaultWriteFile(path, data)
}
