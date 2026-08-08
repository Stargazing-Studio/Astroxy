// Package entry implements the proxy entry listeners: an HTTP CONNECT proxy on
// httpPort and a SOCKS5 proxy on socksPort. It selects a healthy upstream node
// via a configurable strategy, forwards the client connection through it,
// records per-node traffic + success/failure counters, and auto-blacklists a
// node after `unhealthyThreshold` consecutive failures.
//
// The package is behind interfaces so tests can stub the node source, the
// forwarder and the metrics/blacklist side effects without opening real
// sockets. When both ports are 0 the service is "disabled": Start is a no-op
// and Active reports false, so the server runs without listeners and tests
// exercise the strategy/metrics/blacklist logic directly.
package entry

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// Strategy names matching API_CONTRACT.md §8.
const (
	StrategyRoundRobin      = "round-robin"
	StrategyRandom         = "random"
	StrategyLeastLatency  = "least-latency"
	StrategyLeastConnections = "least-connections"
	StrategyWeighted      = "weighted"
)

// Config configures the entry service.
type Config struct {
	BindAddress        string
	HTTPPort           int
	SOCKSPort           int
	AllowLan           bool
	EnableMultiPort    bool
	PortRangeStart     int
	PortRangeEnd       int
	Strategy           string
	MaxRetries         int
	RetryDelayMs       int
	UnhealthyThreshold int
	AutoBlacklist      bool
}

// NodeSource supplies the candidate nodes the selector picks from. The
// implementation (backed by the store, filtered to healthy + enabled) is
// injected so tests can stub it.
type NodeSource interface {
	// HealthyNodes returns the nodes eligible to serve traffic (healthy and
	// enabled). The slice is owned by the caller.
	HealthyNodes(ctx context.Context) ([]model.Proxy, error)
}

// Blacklister is informed when a node crosses the failure threshold so the
// store can persist the blacklisted status. The metrics counter is updated
// regardless; this hook persists the decision.
type Blacklister interface {
	Blacklist(nodeID, reason string) error
}

// Forwarder opens a connection to the upstream node and bridges it to the
// client connection, returning the bytes uploaded/downloaded and an error.
// The implementation is injected so tests use a stub.
type Forwarder interface {
	// Forward bridges client <-> node until either side closes. up/down are
	// the bytes flowing from the client / to the client respectively.
	Forward(ctx context.Context, client net.Conn, node model.Proxy, target string) (up, down uint64, err error)
}

// Dialer dials the upstream node. Used by the default forwarder.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Recorder captures the per-node metrics side effects. The metrics package
// implements this; tests use a stub.
type Recorder interface {
	RecordTraffic(nodeID string, up, down uint64)
	RecordSuccess(nodeID string)
	RecordFailure(nodeID string) int64 // returns the new fail streak
	ResetFailStreak(nodeID string)
	IncActive(nodeID string)
	DecActive(nodeID string)
}

// Service is the entry listener service. It is safe to construct even when
// disabled (ports == 0); Start then does nothing.
type Service struct {
	cfg       Config
	source    NodeSource
	selector  Selector
	forwarder Forwarder
	recorder  Recorder
	blacklist Blacklister

	mu      sync.Mutex
	httpLn  net.Listener
	socksLn net.Listener
	running atomic.Bool
	wg      sync.WaitGroup
	cancel  context.CancelFunc
}

// Option configures a Service.
type Option func(*Service)

// WithForwarder injects a Forwarder (tests).
func WithForwarder(f Forwarder) Option { return func(s *Service) { s.forwarder = f } }

// WithRecorder injects a Recorder (tests).
func WithRecorder(r Recorder) Option { return func(s *Service) { s.recorder = r } }

// WithBlacklister injects a Blacklister (tests).
func WithBlacklister(b Blacklister) Option { return func(s *Service) { s.blacklist = b } }

// WithDialer injects a Dialer for the default forwarder.
func WithDialer(d Dialer) Option {
	return func(s *Service) {
		if s.forwarder == nil {
			s.forwarder = &tcpForwarder{dialer: d}
		}
	}
}

// New constructs a Service. A nil recorder is safe (no-op); a nil forwarder
// uses the default TCP bridging forwarder.
func New(cfg Config, source NodeSource, opts ...Option) *Service {
	s := &Service{
		cfg:      cfg,
		source:   source,
		selector: NewSelector(cfg.Strategy),
	}
	for _, o := range opts {
		o(s)
	}
	if s.recorder == nil {
		s.recorder = noopRecorder{}
	}
	if s.forwarder == nil {
		s.forwarder = &tcpForwarder{dialer: netDialer{}}
	}
	return s
}

// Disabled reports whether the service is configured without listeners.
func (s *Service) Disabled() bool {
	return s.cfg.HTTPPort == 0 && s.cfg.SOCKSPort == 0
}

// Active reports whether at least one listener is running.
func (s *Service) Active() (http, socks bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.httpLn != nil, s.socksLn != nil
}

// Start opens the configured listeners and serves until ctx is cancelled or
// Stop is called. When disabled it returns nil immediately.
func (s *Service) Start(ctx context.Context) error {
	if s.Disabled() {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel

	if s.cfg.HTTPPort > 0 {
		addr := joinHostPort(s.cfg.BindAddress, s.cfg.HTTPPort, s.cfg.AllowLan)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			cancel()
			return err
		}
		s.mu.Lock()
		s.httpLn = ln
		s.mu.Unlock()
		s.running.Store(true)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveHTTP(ctx, ln)
		}()
	}
	if s.cfg.SOCKSPort > 0 {
		addr := joinHostPort(s.cfg.BindAddress, s.cfg.SOCKSPort, s.cfg.AllowLan)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			cancel()
			_ = s.closeHTTP()
			return err
		}
		s.mu.Lock()
		s.socksLn = ln
		s.mu.Unlock()
		s.running.Store(true)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveSOCKS(ctx, ln)
		}()
	}
	return nil
}

// Stop closes the listeners and waits for in-flight handlers to finish.
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	_ = s.closeHTTP()
	_ = s.closeSOCKS()
	s.wg.Wait()
	s.running.Store(false)
}

func (s *Service) closeHTTP() error {
	s.mu.Lock()
	ln := s.httpLn
	s.httpLn = nil
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (s *Service) closeSOCKS() error {
	s.mu.Lock()
	ln := s.socksLn
	s.socksLn = nil
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// handleConnection is the shared per-connection logic: select a node, forward,
// record traffic + outcome, auto-blacklist on threshold. It is the unit the
// tests drive directly (with stub forwarders) without opening a real socket.
func (s *Service) handleConnection(ctx context.Context, client net.Conn, target string) {
	defer func() { _ = client.Close() }()

	nodes, err := s.source.HealthyNodes(ctx)
	if err != nil || len(nodes) == 0 {
		return
	}
	node, ok := s.selector.Select(nodes)
	if !ok {
		return
	}
	s.recorder.IncActive(node.ID)
	defer s.recorder.DecActive(node.ID)

	up, down, ferr := s.forwarder.Forward(ctx, client, node, target)
	s.recorder.RecordTraffic(node.ID, up, down)
	if ferr != nil {
		streak := s.recorder.RecordFailure(node.ID)
		if s.cfg.AutoBlacklist && s.cfg.UnhealthyThreshold > 0 && streak >= int64(s.cfg.UnhealthyThreshold) {
			if s.blacklist != nil {
				_ = s.blacklist.Blacklist(node.ID, ferr.Error())
			}
		}
		return
	}
	s.recorder.RecordSuccess(node.ID)
}

// serveHTTP accepts connections and serves HTTP CONNECT proxying.
func (s *Service) serveHTTP(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.serveHTTPConn(ctx, c)
		}(conn)
	}
}

// serveHTTPConn reads the CONNECT request line and bridges to the target via
// a selected node. Only the CONNECT method is supported (the entry proxy is a
// tunnel, not a forwarding HTTP proxy). It writes the standard 200 reply to
// the client before bridging so the client knows the tunnel is up.
func (s *Service) serveHTTPConn(ctx context.Context, client net.Conn) {
	br := bufio.NewReader(client)
	target, err := readCONNECTRequest(br)
	if err != nil {
		_ = client.Close()
		return
	}
	// Acknowledge the tunnel to the client before bridging. The client then
	// sends its TLS / plaintext bytes through the tunnel.
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = client.Close()
		return
	}
	// The bufConn yields any bytes the handshake buffered beyond the request
	// before reading the socket again.
	s.handleConnection(ctx, &drainConn{r: br, Conn: client}, target)
}

// serveSOCKS accepts connections and serves SOCKS5.
func (s *Service) serveSOCKS(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.serveSOCKSConn(ctx, c)
		}(conn)
	}
}

// serveSOCKSConn performs the SOCKS5 handshake (no-auth) then bridges to the
// target via a selected node.
func (s *Service) serveSOCKSConn(ctx context.Context, client net.Conn) {
	target, err := socks5Handshake(client)
	if err != nil {
		_ = client.Close()
		return
	}
	s.handleConnection(ctx, client, target)
}

// joinHostPort builds the listen address honoring allowLan. When allowLan is
// false the listener binds to 127.0.0.1 only.
func joinHostPort(bind string, port int, allowLan bool) string {
	host := bind
	if !allowLan {
		host = "127.0.0.1"
	}
	if host == "" {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, itoaE(port))
}

// itoaE is a small int -> string helper.
func itoaE(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// --- noopRecorder ----------------------------------------------------------

type noopRecorder struct{}

func (noopRecorder) RecordTraffic(string, uint64, uint64)  {}
func (noopRecorder) RecordSuccess(string)                  {}
func (noopRecorder) RecordFailure(string) int64            { return 0 }
func (noopRecorder) ResetFailStreak(string)                {}
func (noopRecorder) IncActive(string)                      {}
func (noopRecorder) DecActive(string)                      {}

// --- default dialer --------------------------------------------------------

// netDialer is the default Dialer backed by net.Dialer.
type netDialer struct{}

func (netDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{}
	return d.DialContext(ctx, network, address)
}

// ErrNoHealthy is returned when no healthy node is available.
var ErrNoHealthy = errors.New("no healthy node available")

// pipe bridges two connections bidirectionally, returning bytes read from a
// (up) and bytes read from b (down). It returns when either side closes or
// errors.
func pipe(a, b net.Conn) (up, down uint64, err error) {
	var wg sync.WaitGroup
	wg.Add(2)
	var upN, downN uint64
	var firstErr error
	var once sync.Once

	copyTo := func(dst io.Writer, src io.Reader, counter *uint64) {
		defer wg.Done()
		n, err := io.Copy(dst, src)
		atomic.AddUint64(counter, uint64(n))
		if err != nil {
			once.Do(func() { firstErr = err })
		}
		// Closing the dst signals EOF to the other direction.
		if c, ok := dst.(closeWriter); ok {
			_ = c.CloseWrite()
		}
	}
	go copyTo(b, a, &upN)
	go copyTo(a, b, &downN)
	wg.Wait()
	return upN, downN, firstErr
}

// closeWriter is implemented by TCP connections to allow half-close.
type closeWriter interface {
	CloseWrite() error
}

// nowE is a small indirection so tests can override timing if needed.
var nowE = func() time.Time { return time.Now() }
