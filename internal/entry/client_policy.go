package entry

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
)

var ErrClientPolicy = errors.New("client access or resource limit denied")

type clientRuntime struct {
	bandwidth map[string]*usage.Bandwidth
	mu        sync.Mutex
	active    map[string]int
	networks  map[string]int
}
type clientContextKey struct{}
type clientContext struct {
	client  APIKey
	runtime *clientRuntime
}

func (k APIKey) matches(raw string) bool {
	return (config.APIKeyConfig{Key: k.Key, KeyHash: k.KeyHash}).Matches(raw)
}
func (s *Service) clientFor(account string) (APIKey, bool) {
	for _, k := range s.snapshotConfig().APIKeys {
		if k.Name == account {
			return k, true
		}
	}
	for _, k := range s.snapshotConfig().APIKeys {
		if k.ID != "" && k.ID == account {
			return k, true
		}
	}
	return APIKey{}, false
}
func (s *Service) ClientPermission(key, profile, operation string) bool {
	service, ok := s.profileService(profile)
	if !ok {
		return false
	}
	for _, k := range service.snapshotConfig().APIKeys {
		if k.matches(key) {
			return k.Policy.Allows(operation, time.Now())
		}
	}
	return false
}

func (s *Service) authorizeClient(ctx context.Context, account, target string) (context.Context, func(), error) {
	client, ok := s.clientFor(account)
	if !ok {
		if account != "" && account != "anon" && account != "token" {
			return ctx, func() {}, ErrClientPolicy
		}
		return ctx, func() {}, nil
	}
	host := canonicalTarget(target)
	if !client.Policy.Allows("entry", time.Now()) || !client.Policy.TargetAllowed(host) {
		return ctx, func() {}, ErrClientPolicy
	}
	id := client.ID
	if id == "" {
		id = account
	}
	s.clients.mu.Lock()
	if client.Policy != nil && client.Policy.MaxConnections > 0 && s.clients.active[id] >= client.Policy.MaxConnections {
		s.clients.mu.Unlock()
		return ctx, func() {}, ErrClientPolicy
	}
	if s.clients.active == nil {
		s.clients.active = map[string]int{}
	}
	s.clients.active[id]++
	if s.clients.bandwidth == nil {
		s.clients.bandwidth = map[string]*usage.Bandwidth{}
	}
	bucket := s.clients.bandwidth[id]
	if bucket == nil {
		bucket = &usage.Bandwidth{}
		s.clients.bandwidth[id] = bucket
	}
	s.clients.mu.Unlock()
	traffic := &clientTraffic{service: s, id: id, bandwidth: bucket, policy: client.Policy}
	if s.usage != nil {
		traffic.reservation = s.usage.Open(id, client.Policy)
		if client.Policy != nil && client.Policy.QuotaBytes != nil {
			account, err := s.usage.Read(ctx, id, client.Policy)
			if err != nil || account.Upload+account.Download+account.Reserved >= *client.Policy.QuotaBytes {
				s.clients.mu.Lock()
				s.clients.active[id]--
				s.clients.mu.Unlock()
				return ctx, func() {}, ErrClientPolicy
			}
		}

	} else if client.Policy != nil && client.Policy.QuotaBytes != nil {
		s.clients.mu.Lock()
		s.clients.active[id]--
		s.clients.mu.Unlock()
		return ctx, func() {}, ErrClientPolicy
	}
	ctx = context.WithValue(ctx, trafficControlKey{}, traffic)
	cancel := func() {}
	if end := usage.PeriodEnd(client.Policy, time.Now()); end != nil {
		ctx, cancel = context.WithDeadline(ctx, *end)
	}
	if client.Policy != nil && client.Policy.ExpiresAt != nil {
		previous := cancel
		var expiryCancel context.CancelFunc
		ctx, expiryCancel = context.WithDeadline(ctx, *client.Policy.ExpiresAt)
		cancel = func() { expiryCancel(); previous() }
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			cancel()
			if reservation := traffic.reservation; reservation != nil {
				settleCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
				if err := reservation.Close(settleCtx); err != nil {
					s.logger.Warnf("entry: usage settlement failed: %v", err)
				}
				done()
			}
			s.clients.mu.Lock()
			s.clients.active[id]--
			if s.clients.active[id] <= 0 {
				delete(s.clients.active, id)
			}
			s.clients.mu.Unlock()
		})
	}
	return context.WithValue(ctx, clientContextKey{}, clientContext{client, &s.clients}), release, nil
}

func (s *Service) clientCandidates(ctx context.Context, nodes []model.Proxy, account string) []model.Proxy {
	client, known := s.clientFor(account)
	if snapshot, ok := ctx.Value(clientContextKey{}).(clientContext); ok {
		client = snapshot.client
		known = true
	}
	if known && !client.Policy.Allows("entry", time.Now()) {
		return nil
	}
	if known && client.Policy != nil && client.Policy.GroupID != "" {
		resolver, ok := s.source.(interface {
			SelectGroup(context.Context, []model.Proxy, string) ([]model.Proxy, error)
		})
		if !ok {
			return nil
		}
		var err error
		nodes, err = resolver.SelectGroup(ctx, nodes, client.Policy.GroupID)
		if err != nil {
			return nil
		}
	}
	out := nodes[:0]
	now := time.Now()
	for _, p := range nodes {
		if len(p.AllowedClientIDs) > 0 && (!known || !slices.Contains(p.AllowedClientIDs, client.ID)) {
			continue
		}
		if known && client.Policy != nil && !client.Policy.Selection.Matches(p, now) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func reserveNetwork(ctx context.Context, node model.Proxy, target string) (func(), error) {
	client, ok := ctx.Value(clientContextKey{}).(clientContext)
	if !ok || client.client.Policy == nil || client.client.Policy.MaxNetworkConnections == 0 {
		return func() {}, nil
	}
	ip, err := netip.ParseAddr(node.EgressIP)
	if err != nil {
		return nil, ErrClientPolicy
	}
	ip = ip.Unmap()
	bits := 24
	if ip.Is6() {
		bits = 64
	}
	prefix := netip.PrefixFrom(ip, bits).Masked().String()
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		host = target
	}
	key := client.client.ID + "\x00" + canonicalTarget(host) + "\x00" + prefix
	runtime := client.runtime
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if runtime.networks[key] >= client.client.Policy.MaxNetworkConnections {
		return nil, ErrClientPolicy
	}
	if runtime.networks == nil {
		runtime.networks = map[string]int{}
	}
	runtime.networks[key]++
	var once sync.Once
	return func() {
		once.Do(func() {
			runtime.mu.Lock()
			runtime.networks[key]--
			if runtime.networks[key] <= 0 {
				delete(runtime.networks, key)
			}
			runtime.mu.Unlock()
		})
	}, nil
}

type networkConn struct {
	net.Conn
	release func()
	once    sync.Once
}

func (c *networkConn) Close() error { err := c.Conn.Close(); c.once.Do(c.release); return err }
func (c *networkConn) CloseWrite() error {
	if conn, ok := c.Conn.(closeWriter); ok {
		return conn.CloseWrite()
	}
	return nil
}
