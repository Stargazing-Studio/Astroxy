package entry

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/logbuf"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/google/uuid"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type ConnectionInfo struct {
	ID           string    `json:"id"`
	Profile      string    `json:"profile"`
	ClientID     string    `json:"clientId"`
	ClientName   string    `json:"clientName"`
	Peer         string    `json:"peer"`
	Target       string    `json:"target"`
	Rule         string    `json:"rule"`
	Action       string    `json:"action"`
	NodeID       string    `json:"nodeId"`
	NodeName     string    `json:"nodeName"`
	ExitIP       string    `json:"exitIp"`
	Stage        string    `json:"stage"`
	Attempts     int       `json:"attempts"`
	Upload       uint64    `json:"upload"`
	Download     uint64    `json:"download"`
	UploadRate   float64   `json:"uploadRate"`
	DownloadRate float64   `json:"downloadRate"`
	StartedAt    time.Time `json:"startedAt"`
}

type liveConnection struct {
	mu                   sync.Mutex
	info                 ConnectionInfo
	up, down             atomic.Uint64
	cancel               context.CancelFunc
	close                func() error
	sampleAt             time.Time
	sampleUp, sampleDown uint64
}
type liveConnectionKey struct{}

func WithConnectionLogs(logs *logbuf.Buffer) Option { return func(s *Service) { s.logs = logs } }

func (s *Service) connectionLog(ctx context.Context, level, message, stage string) {
	if s.logs == nil {
		return
	}
	c := liveFrom(ctx)
	if c == nil {
		return
	}
	info := c.snapshot()
	s.logs.AppendEntry(logbuf.Entry{Profile: info.Profile, Level: level, Message: message, ProxyID: info.NodeID, ClientID: info.ClientID, Actor: info.ClientName, Target: info.Target, Stage: stage, ConnectionID: info.ID, IP: info.Peer})
}

func liveFrom(ctx context.Context) *liveConnection {
	v, _ := ctx.Value(liveConnectionKey{}).(*liveConnection)
	return v
}
func (s *Service) beginConnection(ctx context.Context, c net.Conn) (context.Context, func()) {
	if liveFrom(ctx) != nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	now := time.Now()
	peer := ""
	if c.RemoteAddr() != nil {
		peer = c.RemoteAddr().String()
	}
	connection := &liveConnection{info: ConnectionInfo{ID: uuid.NewString(), Profile: s.profileName, Peer: peer, StartedAt: now, Stage: "handshake"}, cancel: cancel, close: c.Close, sampleAt: now}
	s.liveMu.Lock()
	if s.live == nil {
		s.live = map[string]*liveConnection{}
	}
	s.live[connection.info.ID] = connection
	s.liveMu.Unlock()
	return context.WithValue(ctx, liveConnectionKey{}, connection), func() {
		s.connectionLog(context.WithValue(ctx, liveConnectionKey{}, connection), "info", "connection closed", "closed")
		cancel()
		s.liveMu.Lock()
		delete(s.live, connection.info.ID)
		s.liveMu.Unlock()
	}
}

func (s *Service) identifyConnection(ctx context.Context, account, target string) {
	c := liveFrom(ctx)
	if c == nil {
		return
	}
	cfg := s.snapshotConfig()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.info.ClientName = account
	c.info.Target = target
	c.info.Stage = "select"
	for _, key := range cfg.APIKeys {
		if key.Name == account {
			c.info.ClientID = key.ID
			break
		}
	}
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		host = target
	}
	action, _, rule := s.explainRule(host)
	c.info.Action = action
	c.info.Rule = rule
}

func liveAttempt(ctx context.Context, node model.Proxy) {
	if c := liveFrom(ctx); c != nil {
		c.mu.Lock()
		c.info.Attempts++
		c.info.Stage = "connect"
		c.info.NodeID = node.ID
		c.info.NodeName = node.DisplayName()
		c.info.ExitIP = node.EgressIP
		c.mu.Unlock()
	}
}
func liveEstablished(ctx context.Context, node model.Proxy) {
	if c := liveFrom(ctx); c != nil {
		c.mu.Lock()
		c.info.Stage = "active"
		c.info.NodeID = node.ID
		c.info.NodeName = node.DisplayName()
		c.info.ExitIP = node.EgressIP
		c.mu.Unlock()
	}
}
func liveTraffic(ctx context.Context, up, down uint64) {
	if c := liveFrom(ctx); c != nil {
		c.up.Add(up)
		c.down.Add(down)
	}
}

func (c *liveConnection) snapshot() ConnectionInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	up, down := c.up.Load(), c.down.Load()
	elapsed := now.Sub(c.sampleAt).Seconds()
	if elapsed >= 0.5 {
		c.info.UploadRate = float64(up-c.sampleUp) / elapsed
		c.info.DownloadRate = float64(down-c.sampleDown) / elapsed
		c.sampleAt = now
		c.sampleUp, c.sampleDown = up, down
	}
	out := c.info
	out.Upload, out.Download = up, down
	return out
}

func (s *Service) Connections(search string) []ConnectionInfo {
	s.liveMu.Lock()
	connections := make([]*liveConnection, 0, len(s.live))
	for _, c := range s.live {
		connections = append(connections, c)
	}
	s.liveMu.Unlock()
	search = strings.ToLower(search)
	out := []ConnectionInfo{}
	for _, c := range connections {
		info := c.snapshot()
		if search == "" || strings.Contains(strings.ToLower(info.Target+" "+info.ClientName+" "+info.ClientID+" "+info.NodeName+" "+info.NodeID+" "+info.Profile), search) {
			out = append(out, info)
		}
	}
	for _, child := range s.profiles {
		out = append(out, child.Connections(search)...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}
func (s *Service) CloseConnection(id string) bool {
	s.liveMu.Lock()
	connection := s.live[id]
	s.liveMu.Unlock()
	if connection != nil {
		connection.cancel()
		_ = connection.close()
		return true
	}
	for _, child := range s.profiles {
		if child.CloseConnection(id) {
			return true
		}
	}
	return false
}

func (s *Service) explainRule(host string) (string, string, string) {
	s.rulesMu.RLock()
	engine := s.rules
	s.rulesMu.RUnlock()
	if engine == nil {
		return RuleActionProxy, "", ""
	}
	return engine.explain(host)
}
