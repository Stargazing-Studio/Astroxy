package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
)

const (
	wsSessionExpired    websocket.StatusCode = 4001
	wsIdentityChanged   websocket.StatusCode = 4003
	wsAuthCheckInterval                      = 15 * time.Second
	wsOperationTimeout                       = 5 * time.Second
)

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, s.wsAcceptOptions(r))
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())
	initial, _ := r.Context().Value(ctxSession).(auth.SessionInfo)
	var busEvents <-chan eventbus.Event
	var schedulerEvents <-chan scheduler.Event
	if s.bus != nil {
		var cancel func()
		busEvents, cancel = s.bus.Subscribe(64)
		defer cancel()
	} else if sc, ok := s.sched.(interface {
		Subscribe() chan scheduler.Event
		Unsubscribe(chan scheduler.Event)
	}); ok {
		sub := sc.Subscribe()
		schedulerEvents = sub
		defer sc.Unsubscribe(sub)
	} else {
		return
	}
	interval := s.wsAuthInterval
	if interval <= 0 {
		interval = wsAuthCheckInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var expiry <-chan time.Time
	if s.auth != nil {
		timer := time.NewTimer(time.Until(initial.Expiry))
		defer timer.Stop()
		expiry = timer.C
	}
	for {
		var message any
		select {
		case <-ctx.Done():
			return
		case <-expiry:
			_ = c.Close(wsSessionExpired, "session expired")
			return
		case <-ticker.C:
			if !s.checkWSSession(ctx, c, r, initial) {
				return
			}
			continue
		case ev, ok := <-busEvents:
			if !ok {
				return
			}
			message = ev
		case ev, ok := <-schedulerEvents:
			if !ok {
				return
			}
			message = schedulerWSMessage(ev)
		}
		if !s.checkWSSession(ctx, c, r, initial) {
			return
		}
		b, err := json.Marshal(message)
		if err != nil {
			return
		}
		writeCtx, cancel := context.WithTimeout(ctx, wsOperationTimeout)
		err = c.Write(writeCtx, websocket.MessageText, b)
		cancel()
		if err != nil {
			return
		}
	}
}

func (s *Server) checkWSSession(ctx context.Context, c *websocket.Conn, r *http.Request, initial auth.SessionInfo) bool {
	checkCtx, cancel := context.WithTimeout(ctx, wsOperationTimeout)
	defer cancel()
	current, err := s.resolveSession(r.WithContext(checkCtx))
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		code, reason := wsSessionExpired, "session no longer valid"
		if errors.Is(err, errAccountUnavailable) || errors.Is(err, auth.ErrSessionUnavailable) {
			code, reason = websocket.StatusTryAgainLater, "session verification unavailable"
		}
		_ = c.Close(code, reason)
		return false
	}
	if current.Username != initial.Username || current.Role != initial.Role {
		_ = c.Close(wsIdentityChanged, "account permissions changed")
		return false
	}
	return true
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

func schedulerWSMessage(ev scheduler.Event) map[string]any {
	msg := map[string]any{
		"type":      ev.Type,
		"done":      ev.Done,
		"total":     ev.Total,
		"healthy":   ev.Alive,
		"skipped":   ev.Skipped,
		"persisted": max(0, ev.Done-ev.Skipped),
		"unhealthy": max(0, ev.Done-ev.Alive-ev.Skipped),
	}
	if ev.JobID != "" {
		msg["job_id"] = ev.JobID
	}
	if ev.Err != "" {
		msg["err"] = ev.Err
	}
	if ev.Source != "" {
		msg["source"] = ev.Source
	}
	if ev.SourceID != "" {
		msg["sourceId"] = ev.SourceID
	}
	if ev.Type == "fetch.done" {
		msg["count"] = ev.Total
	}
	return msg
}
