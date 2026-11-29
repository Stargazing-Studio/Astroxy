package entry

import (
	"context"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/google/uuid"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

type feedbackReceipt struct {
	ClientID, NodeID, Target string
	Expires                  time.Time
}
type feedbackKey struct{ ClientID, Target, NodeID string }
type feedbackRate struct {
	Since time.Time
	Count int
}
type feedbackState struct {
	overrides map[feedbackKey]feedbackOverride
	lastSweep time.Time
	mu        sync.Mutex
	receipts  map[string]feedbackReceipt
	cooldowns map[feedbackKey]time.Time
	rates     map[string]feedbackRate
}

type feedbackOverride struct {
	LeaseID    string
	Generation uint64
	NodeID     string
	Expires    time.Time
}
type FeedbackInput struct {
	Receipt         string `json:"receipt"`
	NodeID          string `json:"nodeId"`
	Target          string `json:"target"`
	CooldownSeconds int    `json:"cooldownSeconds"`
}

var ErrFeedbackLimit = errors.New("feedback rate or capacity limit reached")

var ErrFeedback = errors.New("feedback receipt does not match this client, node or target")

func canonicalTarget(target string) string {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		host = target
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}
func validFeedbackTarget(target string) bool {
	return target != "" && len(target) <= 253 && !strings.ContainsAny(target, " /@?#\r\n\x00")
}
func (s *Service) clientID(account string) string {
	for _, key := range s.snapshotConfig().APIKeys {
		if key.Name == account || key.ID != "" && key.ID == account {
			if key.ID == "" {
				return key.Name
			}
			return key.ID
		}
	}
	return account
}
func (s *Service) ClientIdentity(key, profile string) (string, string, bool) {
	if profile != "" && profile != s.profileName && profile != s.profileID {
		for _, child := range s.profiles {
			if child.profileName == profile || child.profileID == profile {
				return child.ClientIdentity(key, profile)
			}
		}
		return "", "", false
	}
	for _, client := range s.snapshotConfig().APIKeys {
		if client.matches(key) && (client.Policy == nil || !client.Policy.Disabled && (client.Policy.ExpiresAt == nil || time.Now().Before(*client.Policy.ExpiresAt))) {
			return client.ID, client.Name, true
		}
	}
	return "", "", false
}

func (s *Service) issueReceipt(id, clientID, nodeID, target string) string {
	if clientID == "" || nodeID == "" || target == "" {
		return ""
	}
	s.feedback.mu.Lock()
	defer s.feedback.mu.Unlock()
	s.feedback.clean(time.Now())
	if len(s.feedback.receipts) >= 4096 {
		return ""
	}
	if id == "" {
		id = uuid.NewString()
	}
	if s.feedback.receipts == nil {
		s.feedback.receipts = map[string]feedbackReceipt{}
	}
	s.feedback.receipts[id] = feedbackReceipt{clientID, nodeID, canonicalTarget(target), time.Now().Add(10 * time.Minute)}
	return id
}
func (s *Service) IssueDistributionReceipt(clientID, nodeID, target string) string {
	target = canonicalTarget(target)
	if !validFeedbackTarget(target) {
		return ""
	}
	return s.issueReceipt("", clientID, nodeID, target)
}
func (f *feedbackState) clean(now time.Time) {
	if now.Sub(f.lastSweep) < time.Second {
		return
	}
	f.lastSweep = now
	for id, r := range f.receipts {
		if !now.Before(r.Expires) {
			delete(f.receipts, id)
		}
	}
	for key, until := range f.cooldowns {
		if !now.Before(until) {
			delete(f.cooldowns, key)
		}
	}
	for id, r := range f.rates {
		if now.Sub(r.Since) > time.Minute {
			delete(f.rates, id)
		}
	}
	for key, override := range f.overrides {
		if !now.Before(override.Expires) {
			delete(f.overrides, key)
		}
	}
}

func (s *Service) feedbackOverrideNode(account, target string, route dynamicRoute, candidates []model.Proxy) (model.Proxy, bool) {
	key := account
	cfg := s.snapshotStickyCfg()
	if route.Active && (route.Session != "" || cfg.Enabled) {
		if route.TTL == 0 {
			route.TTL = cfg.TTLSeconds
			if route.TTL <= 0 {
				route.TTL = 600
			}
		}
		key = route.accountKey(account)
	}
	lease, ok := s.sticky.GetLease(key)
	if !ok {
		return model.Proxy{}, false
	}
	clientID := s.clientID(account)
	s.feedback.mu.Lock()
	defer s.feedback.mu.Unlock()
	scope := feedbackKey{clientID, canonicalTarget(target), lease.NodeID}
	until := s.feedback.cooldowns[scope]
	if !time.Now().Before(until) {
		return model.Proxy{}, false
	}
	if saved, ok := s.feedback.overrides[scope]; ok && saved.LeaseID == lease.ID && saved.Generation == lease.Generation && time.Now().Before(saved.Expires) {
		for _, p := range candidates {
			if p.ID == saved.NodeID {
				return p, true
			}
		}
	}
	chosen, ok := s.snapshotSelector().Select(candidates)
	if !ok {
		return model.Proxy{}, false
	}
	if s.feedback.overrides == nil {
		s.feedback.overrides = map[feedbackKey]feedbackOverride{}
	}
	if len(s.feedback.overrides) < 10000 {
		s.feedback.overrides[scope] = feedbackOverride{lease.ID, lease.Generation, chosen.ID, until}
	}
	return chosen, true
}

func (s *Service) Feedback(clientID, profile string, input FeedbackInput) error {
	if profile != "" && profile != s.profileName && profile != s.profileID {
		for _, child := range s.profiles {
			if child.profileName == profile || child.profileID == profile {
				return child.Feedback(clientID, profile, input)
			}
		}
		return ErrFeedback
	}
	target := canonicalTarget(input.Target)
	if !validFeedbackTarget(target) || input.CooldownSeconds < 1 || input.CooldownSeconds > 3600 {
		return errors.New("target is required and cooldownSeconds must be 1–3600")
	}
	s.feedback.mu.Lock()
	defer s.feedback.mu.Unlock()
	now := time.Now()
	s.feedback.clean(now)
	r, ok := s.feedback.receipts[input.Receipt]
	if !ok || !now.Before(r.Expires) || r.ClientID != clientID || r.NodeID != input.NodeID || r.Target != target {
		return ErrFeedback
	}
	rate := s.feedback.rates[clientID]
	if now.Sub(rate.Since) > time.Minute {
		rate = feedbackRate{Since: now}
	}
	if rate.Count >= 60 {
		return ErrFeedbackLimit
	}
	rate.Count++
	if s.feedback.rates == nil {
		s.feedback.rates = map[string]feedbackRate{}
	}
	s.feedback.rates[clientID] = rate
	key := feedbackKey{clientID, target, input.NodeID}
	if _, exists := s.feedback.cooldowns[key]; !exists {
		own := 0
		for k := range s.feedback.cooldowns {
			if k.ClientID == clientID {
				own++
			}
		}
		if own >= 1000 || len(s.feedback.cooldowns) >= 10000 {
			return ErrFeedbackLimit
		}
	}
	if s.feedback.cooldowns == nil {
		s.feedback.cooldowns = map[feedbackKey]time.Time{}
	}
	s.feedback.cooldowns[key] = now.Add(time.Duration(input.CooldownSeconds) * time.Second)
	return nil
}

func (s *Service) feedbackCandidates(ctx context.Context, nodes []model.Proxy, target, account string) []model.Proxy {
	clientID := s.clientID(account)
	target = canonicalTarget(target)
	s.feedback.mu.Lock()
	defer s.feedback.mu.Unlock()
	now := time.Now()
	if len(s.feedback.cooldowns) == 0 {
		return nodes
	}
	out := nodes[:0]
	for _, p := range nodes {
		if until := s.feedback.cooldowns[feedbackKey{clientID, target, p.ID}]; now.Before(until) {
			continue
		}
		out = append(out, p)
	}
	return out
}
func (s *Service) leaseCooled(account, target string, route dynamicRoute) bool {
	account = s.clientID(account)
	key := account
	cfg := s.snapshotStickyCfg()
	if route.Active && (route.Session != "" || cfg.Enabled) {
		if route.TTL == 0 {
			route.TTL = cfg.TTLSeconds
			if route.TTL <= 0 {
				route.TTL = 600
			}
		}
		key = route.accountKey(account)
	}
	lease, ok := s.sticky.GetLease(key)
	if !ok {
		return false
	}
	clientID := s.clientID(account)
	s.feedback.mu.Lock()
	defer s.feedback.mu.Unlock()
	return time.Now().Before(s.feedback.cooldowns[feedbackKey{clientID, canonicalTarget(target), lease.NodeID}])
}

type FeedbackReceipt struct {
	ID        string    `json:"id"`
	NodeID    string    `json:"nodeId"`
	Target    string    `json:"target"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *Service) Receipts(clientID, profile string) []FeedbackReceipt {
	service, ok := s.profileService(profile)
	if !ok {
		return []FeedbackReceipt{}
	}
	service.feedback.mu.Lock()
	defer service.feedback.mu.Unlock()
	out := []FeedbackReceipt{}
	now := time.Now()
	for id, r := range service.feedback.receipts {
		if r.ClientID == clientID && now.Before(r.Expires) {
			out = append(out, FeedbackReceipt{id, r.NodeID, r.Target, r.Expires})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExpiresAt.After(out[j].ExpiresAt) })
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}
func (s *Service) ClientAccount(clientID, profile string) (string, bool) {
	service, ok := s.profileService(profile)
	if !ok {
		return "", false
	}
	for _, client := range service.snapshotConfig().APIKeys {
		if client.ID == clientID {
			return client.Name, true
		}
	}
	return "", false
}

func (s *Service) FilterDistributionCandidates(ctx context.Context, key, target string, nodes []model.Proxy) []model.Proxy {
	_, account, ok := s.ClientIdentity(key, "")
	if !ok {
		return nodes
	}
	return s.feedbackCandidates(ctx, nodes, target, account)
}

func (s *Service) IssueScopedDistributionReceipt(profile, clientID, nodeID, target string) string {
	child, ok := s.profileService(profile)
	if !ok {
		return ""
	}
	return child.IssueDistributionReceipt(clientID, nodeID, target)
}
func (s *Service) FilterScopedDistributionCandidates(ctx context.Context, profile, key, target string, nodes []model.Proxy) []model.Proxy {
	child, ok := s.profileService(profile)
	if !ok {
		return nil
	}
	return child.FilterDistributionCandidates(ctx, key, target, nodes)
}
