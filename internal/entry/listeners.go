package entry

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/eventbus"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
)

type boundListener struct {
	net.Listener
	protocol string
	port     int
}

type ListenerStatus struct {
	HTTP       bool                    `json:"http"`
	SOCKS      bool                    `json:"socks"`
	MixedPorts []int                   `json:"mixed_ports"`
	Profiles   []ProfileListenerStatus `json:"profiles,omitempty"`
}

type ProfileListenerStatus struct {
	Name        string `json:"name"`
	BindAddress string `json:"bind_address"`
	Ports       []int  `json:"ports"`
}

func (s *Service) Disabled() bool {
	cfg := s.snapshotConfig()
	return cfg.HTTPPort == 0 && cfg.SOCKSPort == 0 && !cfg.EnableMultiPort && len(s.profiles) == 0
}

// ListenerStatus reflects bound sockets, independent of pending configuration.
func (s *Service) ListenerStatus() ListenerStatus {
	s.mu.Lock()
	status := ListenerStatus{MixedPorts: []int{}}
	for _, ln := range s.listeners {
		switch ln.protocol {
		case "http":
			status.HTTP = true
		case "socks":
			status.SOCKS = true
		case "mixed":
			status.HTTP, status.SOCKS = true, true
			status.MixedPorts = append(status.MixedPorts, ln.port)
		}
	}
	s.mu.Unlock()
	for _, child := range s.profiles {
		live := child.ListenerStatus()
		status.HTTP = status.HTTP || live.HTTP
		status.SOCKS = status.SOCKS || live.SOCKS
		status.Profiles = append(status.Profiles, ProfileListenerStatus{Name: child.profileName, BindAddress: child.snapshotConfig().BindAddress, Ports: live.MixedPorts})
	}
	return status
}

func (s *Service) Active() (http, socks bool) {
	status := s.ListenerStatus()
	return status.HTTP, status.SOCKS
}

func (cfg Config) listenerPlan() ([]boundListener, error) {
	if cfg.HTTPPort < 0 || cfg.HTTPPort > 65535 || cfg.SOCKSPort < 0 || cfg.SOCKSPort > 65535 {
		return nil, errors.New("entry: HTTP and SOCKS ports must be between 0 and 65535")
	}
	if cfg.HTTPPort > 0 && cfg.HTTPPort == cfg.SOCKSPort {
		return nil, errors.New("entry: HTTP and SOCKS ports must differ")
	}
	var plan []boundListener
	if cfg.HTTPPort > 0 {
		plan = append(plan, boundListener{protocol: "http", port: cfg.HTTPPort})
	}
	if cfg.SOCKSPort > 0 {
		plan = append(plan, boundListener{protocol: "socks", port: cfg.SOCKSPort})
	}
	if cfg.EnableMultiPort {
		if cfg.PortRangeStart < 1 || cfg.PortRangeEnd > 65535 || cfg.PortRangeStart > cfg.PortRangeEnd {
			return nil, errors.New("entry: multi-port range must satisfy 1 <= start <= end <= 65535")
		}
		for port := cfg.PortRangeStart; port <= cfg.PortRangeEnd; port++ {
			if port == cfg.HTTPPort || port == cfg.SOCKSPort {
				return nil, fmt.Errorf("entry: multi-port range overlaps dedicated port %d", port)
			}
			plan = append(plan, boundListener{protocol: "mixed", port: port})
		}
	}
	return plan, nil
}

// Start binds the complete configuration before accepting any connections.
func (s *Service) Start(ctx context.Context) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.cancel != nil {
		return errors.New("entry: already started; stop before starting again")
	}
	if s.profileErr != nil {
		return s.profileErr
	}
	services := append([]*Service{s}, s.profiles...)
	plans := make([][]boundListener, len(services))
	committed := false
	defer func() {
		if !committed {
			for _, plan := range plans {
				for _, ln := range plan {
					if ln.Listener != nil {
						_ = ln.Close()
					}
				}
			}
		}
	}()
	for index, service := range services {
		cfg := service.snapshotConfig()
		plan, err := cfg.listenerPlan()
		if err != nil {
			return err
		}
		plans[index] = plan
		for i := range plan {
			addr := joinHostPort(cfg.BindAddress, plan[i].port, cfg.AllowLan)
			ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
			if err != nil {
				return fmt.Errorf("entry: listen %s %s: %w", plan[i].protocol, addr, err)
			}
			plan[i].Listener = ln
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(plans[0]) == 0 && len(s.profiles) == 0 {
		return nil
	}
	committed = true
	rootCtx := s.startBound(ctx, plans[0])
	for i, child := range s.profiles {
		child.startBound(rootCtx, plans[i+1])
	}
	return nil
}

func (s *Service) startBound(ctx context.Context, plan []boundListener) context.Context {
	cfg := s.snapshotConfig()
	ctx, s.cancel = context.WithCancel(ctx)
	s.mu.Lock()
	s.listeners = plan
	s.mu.Unlock()
	if len(plan) > 0 && !s.HasAuth() {
		s.logger.Warnf("entry: entry listener has no auth — open proxy (set entry.auth_token or entry.api_keys)")
		if s.bus != nil {
			s.bus.Publish(eventbus.LogEvent("warn", "entry listener has no auth — open proxy (set entry.auth_token or entry.api_keys)"))
		}
	}
	if cfg.AllowPrivateTargets {
		s.logger.Warnf("entry: allow_private_targets=true — private targets allowed")
	}
	if (cfg.Sticky.Enabled || cfg.DynamicRouting) && s.sticky != nil {
		s.cleaner = sticky.NewLeaseCleaner(s.sticky, 0, 0)
		s.cleaner.Start()
	}
	s.wg.Add(len(plan) + 1)
	go func() {
		defer s.wg.Done()
		<-ctx.Done()
		s.closeListeners()
		s.closeTrackedConns()
	}()
	for _, ln := range plan {
		go func() {
			defer s.wg.Done()
			s.serveListener(ctx, ln)
		}()
	}
	return ctx
}

func (s *Service) Stop() {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	for _, child := range s.profiles {
		child.Stop()
	}
	if s.cleaner != nil {
		s.cleaner.Stop()
		s.cleaner = nil
	}
	s.closeListeners()
	s.closeTrackedConns()
	s.wg.Wait()
	s.cancel = nil
}

func (s *Service) closeListeners() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ln := range s.listeners {
		_ = ln.Close()
	}
	s.listeners = nil
}

func (s *Service) serveListener(ctx context.Context, ln boundListener) {
	backoff := initialAcceptBackoff
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			s.logger.Warnf("entry: %s accept on %d: %v", ln.protocol, ln.port, err)
			sleepAccept(backoff)
			if backoff < maxAcceptBackoff {
				backoff *= 2
			}
			continue
		}
		backoff = initialAcceptBackoff
		client, release := s.trackConn(conn)
		// Register before checking cancellation so shutdown cannot miss this socket.
		if ctx.Err() != nil {
			release()
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer release()
			connectionCtx, finish := s.beginConnection(ctx, client)
			defer finish()
			switch ln.protocol {
			case "http":
				s.serveHTTPConn(connectionCtx, client)
			case "socks":
				s.serveSOCKSConn(connectionCtx, client)
			case "mixed":
				s.serveMixedConn(connectionCtx, client)
			}
		}()
	}
}

func (s *Service) serveMixedConn(ctx context.Context, client net.Conn) {
	_ = client.SetReadDeadline(time.Now().Add(inboundHandshakeTimeout))
	reader := bufio.NewReader(client)
	first, err := reader.Peek(1)
	if err != nil {
		return
	}
	buffered := &drainConn{Conn: client, r: reader}
	if first[0] == 5 {
		s.serveSOCKSConn(ctx, buffered)
	} else {
		s.serveHTTPConn(ctx, buffered)
	}
}
