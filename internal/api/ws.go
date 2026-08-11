package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/coder/websocket"

	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
)

// handleWS upgrades the connection and streams bus events to the client as
// JSON until the connection closes. When no bus is configured it falls back to
// the scheduler's own progress subscription (the legacy channel).
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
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
		Unsubscribe(ch chan scheduler.Event)
	}); ok {
		sub := sc.Subscribe()
		defer sc.Unsubscribe(sub)
		s.streamScheduler(ctx, c, sub)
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
