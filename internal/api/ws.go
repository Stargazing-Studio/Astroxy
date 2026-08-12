package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
)

// handleWS upgrades the connection and streams bus events to the client as
// JSON until the connection closes. When no bus is configured it falls back to
// the scheduler's own progress subscription (the legacy channel).
//
// Origin validation: the WS upgrade no longer uses InsecureSkipVerify (which
// disabled all origin checks and exposed the WS to cross-site WebSocket
// hijacking). Instead we pass the configured CORS allowlist as
// OriginPatterns so coder/websocket rejects upgrades whose Origin is neither
// same-host nor in the allowlist. The ?token= query remains the auth
// mechanism (browsers cannot set custom WS headers) but is now only effective
// when combined with an Origin match: even if a token leaks into a referer or
// log, a cross-site attacker cannot open the WS because their Origin will not
// match.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, s.wsAcceptOptions(r))
	if err != nil {
		return
	}
	defer c.CloseNow()

	ctx := c.CloseRead(r.Context())

	if s.bus != nil {
		s.streamBus(ctx, c)
		return
	}
	// Legacy scheduler-channel fallback.
	if sc, ok := s.sched.(interface {
		Subscribe() chan scheduler.Event
		Unsubscribe(chan scheduler.Event)
	}); ok {
		sub := sc.Subscribe()
		defer sc.Unsubscribe(sub)
		s.streamScheduler(ctx, c, sub)
	}
}

// wsAcceptOptions builds the coder/websocket AcceptOptions for the current
// request. It NEVER sets InsecureSkipVerify. OriginPatterns is seeded from
// the CORS allowlist (when set) so the WS library's own origin check
// (authenticateOrigin) admits only allowed origins. coder/websocket always
// admits a same-host Origin (r.Host == origin.Host) and a missing Origin
// header, so same-origin browser clients work without configuration.
func (s *Server) wsAcceptOptions(r *http.Request) *websocket.AcceptOptions {
	s.cfgMu.RLock()
	origins := append([]string(nil), s.cfg.API.CORSOrigins...)
	s.cfgMu.RUnlock()

	patterns := make([]string, 0, len(origins))
	for _, o := range origins {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		// coder/websocket's match() treats patterns containing "://" as a full
		// scheme://host match against the Origin's scheme://host. We pass the
		// allowlist entries verbatim so they are matched as full origins
		// (which is what the CORS allowlist stores).
		patterns = append(patterns, strings.ToLower(o))
	}
	return &websocket.AcceptOptions{
		OriginPatterns: patterns,
		// InsecureSkipVerify stays false: we want the library's origin check
		// to run. When patterns is empty and the request has a cross-site
		// Origin, the upgrade is rejected (same-host Origins and missing
		// Origin headers are still admitted by the library's own rule).
	}
}

// streamBus forwards every eventbus.Event to the client as JSON.
func (s *Server) streamBus(ctx context.Context, c *websocket.Conn) {
	ch, cancel := s.bus.Subscribe(64)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(ev)
			if err := c.Write(ctx, websocket.MessageText, b); err != nil {
				return
			}
		}
	}
}

// streamScheduler forwards the legacy scheduler progress channel.
func (s *Server) streamScheduler(ctx context.Context, c *websocket.Conn, sub chan scheduler.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub:
			if !ok {
				return
			}
			msg := map[string]any{
				"type":      ev.Type,
				"done":      ev.Done,
				"total":     ev.Total,
				"healthy":   ev.Alive,
				"unhealthy": ev.Total - ev.Alive,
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
