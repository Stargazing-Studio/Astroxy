package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/scheduler"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

func dialSessionWS(t *testing.T, s *Server, token string) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(s.Router())
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, strings.Replace(srv.URL, "http://", "ws://", 1)+"/api/ws?token="+token, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func openSessionWS(t *testing.T, s *Server, token string) *websocket.Conn {
	t.Helper()
	c := dialSessionWS(t, s, token)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Wait for the subscription before changing identity.
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				s.bus.Publish(eventbus.LogEvent("info", "warm-up"))
			}
		}
	}()
	_, _, err := c.Read(ctx)
	require.NoError(t, err)
	return c
}

func TestWebSocketRechecksIdleSharedSession(t *testing.T) {
	a, b, st, _ := sharedSessionServers(t)
	b.bus = eventbus.New()
	defer b.bus.Close()
	b.wsAuthInterval = 20 * time.Millisecond
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "alice", Username: "alice", Role: store.RoleViewer}))
	token, _ := a.auth.IssueSession("alice", "viewer", false)
	c := openSessionWS(t, b, token)
	require.NoError(t, a.auth.InvalidateSession(token))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		if err != nil {
			require.Equal(t, wsSessionExpired, websocket.CloseStatus(err))
			break
		}
	}
}

func TestWebSocketExplicitTokenOverridesCookie(t *testing.T) {
	for _, validQuery := range []bool{true, false} {
		t.Run(map[bool]string{true: "stale cookie", false: "stale explicit token"}[validQuery], func(t *testing.T) {
			s, a := newCORSServer(t, nil)
			token, _, err := a.Login("admin", false, "127.0.0.1")
			require.NoError(t, err)
			query, cookie := token, "stale-cookie"
			if !validQuery {
				query, cookie = "stale-token", token
			}
			srv := httptest.NewServer(s.Router())
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			header := http.Header{}
			header.Set("Cookie", "session="+cookie)
			c, res, err := websocket.Dial(ctx, strings.Replace(srv.URL, "http://", "ws://", 1)+"/api/ws?token="+query, &websocket.DialOptions{HTTPHeader: header})
			if validQuery {
				require.NoError(t, err)
				_ = c.CloseNow()
			} else {
				require.Error(t, err)
				require.NotNil(t, res)
				require.Equal(t, http.StatusUnauthorized, res.StatusCode)
			}
		})
	}
}

type wsTestScheduler struct {
	fakeScheduler
	sub          chan scheduler.Event
	ready        chan struct{}
	unsubscribed chan struct{}
}

func (s *wsTestScheduler) Subscribe() chan scheduler.Event  { close(s.ready); return s.sub }
func (s *wsTestScheduler) Unsubscribe(chan scheduler.Event) { close(s.unsubscribed) }

func TestWebSocketLegacyStreamRevalidatesSession(t *testing.T) {
	s, st, _, a := newServer(t)
	s.bus = nil
	sc := &wsTestScheduler{sub: make(chan scheduler.Event, 1), ready: make(chan struct{}), unsubscribed: make(chan struct{})}
	s.sched = sc
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "alice", Username: "alice", Role: store.RoleOperator}))
	token, _ := a.IssueSession("alice", "operator", false)
	c := dialSessionWS(t, s, token)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	select {
	case <-sc.ready:
	case <-ctx.Done():
		t.Fatal("subscription not ready")
	}
	sc.sub <- scheduler.Event{Type: "check.progress", JobID: "job", Done: 3, Total: 5, Alive: 2, Err: "example"}
	_, payload, err := c.Read(ctx)
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"check.progress","job_id":"job","done":3,"total":5,"healthy":2,"unhealthy":1,"persisted":3,"skipped":0,"err":"example"}`, string(payload))
	for _, eventType := range []string{"fetch.start", "fetch.done", "fetch.error"} {
		sc.sub <- scheduler.Event{Type: eventType, Source: "shared name", SourceID: "source-one", Total: 0, JobID: "fetch", Err: "example"}
		_, payload, err = c.Read(ctx)
		require.NoError(t, err)
		var event map[string]any
		require.NoError(t, json.Unmarshal(payload, &event))
		require.Equal(t, "source-one", event["sourceId"])
		require.Equal(t, "shared name", event["source"])
		require.Equal(t, eventType, event["type"])
		if eventType == "fetch.done" {
			require.Equal(t, float64(0), event["count"])
		}
	}
	require.NoError(t, a.InvalidateSession(token))
	sc.sub <- scheduler.Event{Type: "check.progress", Done: 4, Total: 5}
	_, _, err = c.Read(ctx)
	require.Equal(t, wsSessionExpired, websocket.CloseStatus(err))
	select {
	case <-sc.unsubscribed:
	case <-ctx.Done():
		t.Fatal("subscription not released")
	}
}

func BenchmarkWebSocketSessionValidation(b *testing.B) {
	for _, backend := range []string{"mem", "sqlite"} {
		b.Run(backend, func(b *testing.B) {
			var st store.Store = store.NewMemStore()
			a := auth.New("test")
			if backend == "sqlite" {
				var err error
				st, err = store.OpenSQLStore("sqlite", filepath.Join(b.TempDir(), "bench.db"))
				if err != nil {
					b.Fatal(err)
				}
				a = auth.New("test", auth.WithTokenStore(st.(interface{ TokenStore() auth.TokenStore }).TokenStore()))
			}
			defer st.Close()
			if err := st.SaveUser(context.Background(), store.User{ID: "alice", Username: "alice", Role: store.RoleViewer}); err != nil {
				b.Fatal(err)
			}
			token, _, err := a.CreateUserSession(context.Background(), "alice", "viewer", "", false)
			if err != nil {
				b.Fatal(err)
			}
			s := New(st, nil, &config.Config{}, "", WithAuth(a))
			r := httptest.NewRequest("GET", "/api/ws?token="+token, nil)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ctx, cancel := context.WithTimeout(r.Context(), wsOperationTimeout)
				_, err := s.resolveSession(r.WithContext(ctx))
				cancel()
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestWebSocketStopsBeforeSendingAfterSessionChange(t *testing.T) {
	for _, action := range []string{"logout", "disable", "role", "password", "delete", "unavailable"} {
		t.Run(action, func(t *testing.T) {
			a, b, sa, _ := sharedSessionServers(t)
			b.bus = eventbus.New()
			defer b.bus.Close()
			u, err := sa.ChangeUser(context.Background(), "alice", func(*store.User) (*store.User, error) {
				return &store.User{ID: "alice", Username: "alice", Role: store.RoleOperator}, nil
			})
			require.NoError(t, err)
			token, _, err := a.auth.CreateUserSession(context.Background(), u.Username, string(u.Role), u.SessionVersion, false)
			require.NoError(t, err)
			c := openSessionWS(t, b, token)
			want := websocket.StatusCode(4001)
			switch action {
			case "logout":
				require.NoError(t, a.auth.InvalidateSession(token))
			case "disable":
				_, err = sa.ChangeUser(context.Background(), u.ID, func(u *store.User) (*store.User, error) { u.Disabled = true; return u, nil })
			case "role":
				want = 4003
				_, err = sa.ChangeUser(context.Background(), u.ID, func(u *store.User) (*store.User, error) { u.Role = store.RoleViewer; return u, nil })
			case "password":
				_, err = sa.ChangeUser(context.Background(), u.ID, func(u *store.User) (*store.User, error) { u.PasswordHash = "replacement"; return u, nil })
			case "delete":
				_, err = sa.ChangeUser(context.Background(), u.ID, func(*store.User) (*store.User, error) { return nil, nil })
			case "unavailable":
				want = websocket.StatusTryAgainLater
				require.NoError(t, b.store.Close())
			}
			require.NoError(t, err)
			b.bus.Publish(eventbus.LogEvent("info", "must not arrive"))
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			for {
				_, payload, readErr := c.Read(ctx)
				if readErr != nil {
					require.Equal(t, want, websocket.CloseStatus(readErr))
					break
				}
				var msg eventbus.Event
				require.NoError(t, json.Unmarshal(payload, &msg))
				require.NotEqual(t, "must not arrive", msg.Message)
			}
		})
	}
}

func TestWebSocketClosesAtIdleSessionExpiry(t *testing.T) {
	s, st, _, _ := newServer(t)
	s.bus = eventbus.New()
	defer s.bus.Close()
	s.auth = auth.New("test", auth.WithTTL(250*time.Millisecond))
	require.NoError(t, st.SaveUser(context.Background(), store.User{ID: "alice", Username: "alice", Role: store.RoleViewer}))
	token, _ := s.auth.IssueSession("alice", "viewer", false)
	c := openSessionWS(t, s, token)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		if err != nil {
			require.Equal(t, websocket.StatusCode(4001), websocket.CloseStatus(err))
			break
		}
	}
}
