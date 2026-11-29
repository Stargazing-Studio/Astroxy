package entry

import (
	"context"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

type DryRunInput struct {
	Target   string `json:"target"`
	Profile  string `json:"profile"`
	ClientID string `json:"clientId"`
	Username string `json:"username"`
}
type DryRunResult struct {
	Stages     []DryRunStage `json:"stages"`
	Target     string        `json:"target"`
	Profile    string        `json:"profile"`
	ClientName string        `json:"clientName"`
	Rule       string        `json:"rule"`
	Action     string        `json:"action"`
	Strategy   string        `json:"strategy"`
	Candidates int           `json:"candidates"`
	NodeID     string        `json:"nodeId"`
	NodeName   string        `json:"nodeName"`
	ExitIP     string        `json:"exitIp"`
	LeaseHit   bool          `json:"leaseHit"`
	Reasons    []string      `json:"reasons"`
}

type DryRunStage struct {
	Name      string `json:"name"`
	Remaining int    `json:"remaining"`
}

func (s *Service) DryRun(ctx context.Context, input DryRunInput) (DryRunResult, error) {
	if input.Profile != "" && input.Profile != s.profileName && input.Profile != s.profileID {
		for _, child := range s.profiles {
			if child.profileName == input.Profile || child.profileID == input.Profile {
				return child.DryRun(ctx, input)
			}
		}
		return DryRunResult{}, errors.New("listener profile is not running")
	}
	result := DryRunResult{Target: strings.TrimSpace(input.Target), Profile: s.profileName, Reasons: []string{}}
	if strings.ContainsAny(result.Target, "/@?#\r\n\x00") {
		return result, errors.New("target must be a host or host:port")
	}
	host, port, err := net.SplitHostPort(result.Target)
	if err != nil {
		host = result.Target
		port = "443"
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}
	if host == "" {
		return result, errors.New("target host is required")
	}
	pn, err := strconv.Atoi(port)
	if err != nil || pn < 1 || pn > 65535 {
		return result, errors.New("invalid target port")
	}
	target := net.JoinHostPort(host, port)
	result.Target = target
	cfg := s.snapshotConfig()
	result.Strategy = cfg.Strategy
	account := ""
	if input.ClientID != "" {
		for _, key := range cfg.APIKeys {
			if key.ID == input.ClientID {
				account = key.Name
				result.ClientName = key.Name
				break
			}
		}
		if account == "" {
			return result, errors.New("client is not authorized for this listener")
		}
	}
	if client, ok := s.clientFor(account); ok && (!client.Policy.Allows("entry", time.Now()) || !client.Policy.TargetAllowed(canonicalTarget(target))) {
		result.Action = RuleActionReject
		result.Reasons = append(result.Reasons, "client_policy_denied")
		return result, nil
	}
	if client, ok := s.clientFor(account); ok && client.Policy != nil {
		s.clients.mu.Lock()
		active := s.clients.active[client.ID]
		s.clients.mu.Unlock()
		if client.Policy.MaxConnections > 0 && active >= client.Policy.MaxConnections {
			result.Action = RuleActionReject
			result.Reasons = append(result.Reasons, "client_connections_exhausted")
			return result, nil
		}
		if client.Policy.QuotaBytes != nil {
			if s.usage == nil {
				return result, errors.New("usage ledger is unavailable")
			}
			a, err := s.usage.Read(ctx, client.ID, client.Policy)
			if err != nil {
				return result, err
			}
			if a.Upload+a.Download+a.Reserved >= *client.Policy.QuotaBytes {
				result.Action = RuleActionReject
				result.Reasons = append(result.Reasons, "client_quota_exhausted")
				return result, nil
			}
		}
	}
	route, err := parseDynamicRoute(input.Username, cfg.DynamicRouting)
	if err != nil {
		return result, err
	}
	ctx = context.WithValue(ctx, routeKey{}, route)
	result.Action, _, result.Rule = s.explainRule(host)
	if route.Active && result.Action == RuleActionDirect {
		result.Action = RuleActionReject
		result.Reasons = append(result.Reasons, "dynamic_route_disallows_direct")
	}
	if blocked, resolveErr := s.checkTarget(ctx, host); blocked {
		result.Action = RuleActionReject
		if resolveErr != nil {
			result.Reasons = append(result.Reasons, "target_resolution_failed")
		} else {
			result.Reasons = append(result.Reasons, "target_address_blocked")
		}
		return result, nil
	}
	if result.Action != RuleActionProxy {
		return result, nil
	}
	if s.source == nil {
		result.Reasons = append(result.Reasons, "no_pool")
		return result, nil
	}
	nodes, err := s.source.HealthyNodes(ctx)
	if err != nil {
		return result, err
	}
	result.Stages = append(result.Stages, DryRunStage{"listener", len(nodes)})
	nodes = routeCandidates(ctx, nodes)
	result.Stages = append(result.Stages, DryRunStage{"dynamic", len(nodes)})
	nodes = s.clientCandidates(ctx, nodes, account)
	result.Stages = append(result.Stages, DryRunStage{"client", len(nodes)})
	nodes = s.feedbackCandidates(ctx, nodes, target, account)
	result.Stages = append(result.Stages, DryRunStage{"feedback", len(nodes)})
	if pinned := s.pinnedNodeID(target); pinned != "" {
		for _, p := range nodes {
			if p.ID == pinned {
				result.Candidates = 1
				result.NodeID = p.ID
				result.NodeName = p.DisplayName()
				result.ExitIP = p.EgressIP
				result.Reasons = append(result.Reasons, "rule_pinned_node")
				return result, nil
			}
		}
		result.Reasons = append(result.Reasons, "pinned_node_unavailable_fallback")
	}
	if cfg.PreferredRegions != "" && cfg.PreferredRegions != "Any" {
		preferred := []model.Proxy{}
		for _, p := range nodes {
			if geo.RegionOf(p.Country) == cfg.PreferredRegions {
				preferred = append(preferred, p)
			}
		}
		if len(preferred) > 0 {
			nodes = preferred
		} else {
			result.Reasons = append(result.Reasons, "preferred_region_empty_fallback")
		}
	}
	result.Candidates = len(nodes)
	if len(nodes) == 0 {
		result.Reasons = append(result.Reasons, "no_matching_healthy_nodes")
		return result, nil
	}
	account = s.clientID(account)
	leaseKey := account
	if route.Active && (route.Session != "" || cfg.Sticky.Enabled) {
		if route.TTL == 0 {
			route.TTL = cfg.Sticky.TTLSeconds
			if route.TTL <= 0 {
				route.TTL = 600
			}
		}
		leaseKey = route.accountKey(account)
	}
	var chosen model.Proxy
	if account != "" && (cfg.Sticky.Enabled || route.Session != "") {
		if lease, ok := s.sticky.GetLease(leaseKey); ok && lease.ExpiryNs > time.Now().UnixNano() {
			for _, p := range nodes {
				if p.ID == lease.NodeID {
					chosen = p
					result.LeaseHit = true
					break
				}
			}
			if chosen.ID == "" {
				for _, p := range nodes {
					if p.EgressIP != "" && p.EgressIP == lease.EgressIP {
						chosen = p
						result.Reasons = append(result.Reasons, "same_exit_recovery")
						break
					}
				}
			}
		}
	}
	if chosen.ID == "" {
		switch selector := s.snapshotSelector().(type) {
		case *roundRobinSelector:
			selector.mu.Lock()
			chosen = nodes[selector.idx%len(nodes)]
			selector.mu.Unlock()
		case *leastLatencySelector:
			chosen, _ = selector.Select(nodes)
		case *leastConnectionsSelector:
			for i := range nodes {
				nodes[i].ActiveConnections = int(s.recorder.Active(nodes[i].ID))
			}
			chosen, _ = selector.Select(nodes)
		default:
			sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
			chosen = nodes[0]
			result.Reasons = append(result.Reasons, "representative_candidate_random_or_weighted")
		}
		if cfg.Sticky.Enabled || route.Session != "" {
			result.Reasons = append(result.Reasons, "new_lease_not_created")
		}
	}
	result.NodeID, result.NodeName, result.ExitIP = chosen.ID, chosen.DisplayName(), chosen.EgressIP
	return result, nil
}
