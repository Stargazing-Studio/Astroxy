package entry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

type routeKey struct{}
type dynamicRoute struct {
	Country, Quality, Session string
	TTL                       int
	Active                    bool
	failure                   *error
}

var errDynamicSessionLimit = errors.New("dynamic session limit reached")

func parseDynamicRoute(username string, enabled bool) (dynamicRoute, error) {
	var route dynamicRoute
	if !strings.HasPrefix(username, "astroxy;") {
		return route, nil
	}
	if !enabled {
		return route, errors.New("dynamic routing is disabled for this listener")
	}
	if len(username) > 255 {
		return route, errors.New("routing username exceeds 255 bytes")
	}
	route.Active = true
	seen := map[string]bool{}
	for _, field := range strings.Split(strings.TrimPrefix(username, "astroxy;"), ";") {
		key, value, ok := strings.Cut(field, "=")
		if !ok || value == "" || seen[key] {
			return route, errors.New("invalid or repeated route parameter")
		}
		seen[key] = true
		switch key {
		case "cc":
			value = strings.ToUpper(value)
			if len(value) != 2 || value[0] < 'A' || value[0] > 'Z' || value[1] < 'A' || value[1] > 'Z' {
				return route, errors.New("cc must be a two-letter country code")
			}
			route.Country = value
		case "type":
			if !slices.Contains([]string{"residential", "datacenter", "vpn", "tor", "proxy", "unknown"}, value) {
				return route, errors.New("unsupported exit type")
			}
			route.Quality = value
		case "session":
			if len(value) > 64 {
				return route, errors.New("session exceeds 64 bytes")
			}
			for _, r := range value {
				if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
					return route, errors.New("session accepts letters, digits, hyphen and underscore only")
				}
			}
			route.Session = value
		case "ttl":
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || n > 86400 {
				return route, errors.New("ttl must be 1–86400 seconds")
			}
			route.TTL = n
		default:
			return route, errors.New("unknown route parameter")
		}
	}
	if seen["ttl"] && route.Session == "" {
		return route, errors.New("ttl requires a session")
	}
	if route.Session != "" && route.TTL == 0 {
		route.TTL = 600
	}
	return route, nil
}

func (r dynamicRoute) matches(p model.Proxy) bool {
	quality := p.IPQualityType
	if quality == "" {
		quality = "unknown"
	}
	return (r.Country == "" || strings.EqualFold(r.Country, p.Country)) && (r.Quality == "" || r.Quality == quality)
}

func routeFromContext(ctx context.Context) dynamicRoute {
	r, _ := ctx.Value(routeKey{}).(dynamicRoute)
	return r
}

func routeCandidates(ctx context.Context, nodes []model.Proxy) []model.Proxy {
	r := routeFromContext(ctx)
	if !r.Active {
		return nodes
	}
	out := nodes[:0]
	for _, p := range nodes {
		if r.matches(p) {
			out = append(out, p)
		}
	}
	return out
}

func (r dynamicRoute) accountKey(account string) string {
	b, _ := json.Marshal([]any{account, r.Country, r.Quality, r.Session, r.TTL})
	return "\x00route/" + string(b)
}

func (s *Service) httpRoute(cfg Config, header string) (dynamicRoute, error) {
	if _, ok := cfg.checkAuth(header); ok {
		return dynamicRoute{}, nil
	}
	_, encoded, ok := strings.Cut(header, " ")
	if !ok {
		return dynamicRoute{}, nil
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return dynamicRoute{}, err
	}
	username, _, _ := strings.Cut(string(b), ":")
	return parseDynamicRoute(username, cfg.DynamicRouting)
}

func (s *Service) dynamicSelect(r dynamicRoute, account, target string, candidates []model.Proxy) (model.Proxy, bool) {
	s.dynamicMu.Lock()
	defer s.dynamicMu.Unlock()
	key := r.accountKey(account)
	now := time.Now().UnixNano()
	if lease, ok := s.sticky.GetLease(key); !ok || lease.ExpiryNs <= now {
		count := s.sticky.ActiveCount("\x00route/", now)
		limit := s.snapshotConfig().MaxDynamicSessions
		if count >= limit {
			if r.failure != nil {
				*r.failure = errDynamicSessionLimit
			}
			return model.Proxy{}, false
		}
	}
	view := newEntryNodeViewFromProxies(candidates)
	pick := wrapP2C(targetDomainForLatency(target), s.latency, stickyLoadAsRouting{s.sticky.Stats()}, routingStrategy(s.snapshotStickyCfg().LoadBalanceStrategy), now, nil)
	result, err := s.sticky.DecideStickyLease(view, key, targetDomainForLatency(target), now, int64(r.TTL)*int64(time.Second), pick)
	if err != nil {
		return model.Proxy{}, false
	}
	for _, p := range candidates {
		if p.ID == result.Lease.NodeID {
			return p, true
		}
	}
	return model.Proxy{}, false
}
