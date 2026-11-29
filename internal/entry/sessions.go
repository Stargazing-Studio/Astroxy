package entry

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/sticky"
	"sort"
	"strings"
	"time"
)

type SessionInfo struct {
	ID         string    `json:"id"`
	Profile    string    `json:"profile"`
	NodeID     string    `json:"nodeId"`
	ExitIP     string    `json:"exitIp"`
	Generation uint64    `json:"generation"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Session    string    `json:"session"`
	Country    string    `json:"country"`
	Quality    string    `json:"quality"`
}
type RotateSessionInput struct {
	Generation     uint64 `json:"generation"`
	IdempotencyKey string `json:"idempotencyKey"`
}

func leaseRoute(key, account string) (dynamicRoute, bool) {
	if key == account {
		return dynamicRoute{}, true
	}
	raw, ok := strings.CutPrefix(key, "\x00route/")
	if !ok {
		return dynamicRoute{}, false
	}
	var parts []json.RawMessage
	if json.Unmarshal([]byte(raw), &parts) != nil || len(parts) != 5 {
		return dynamicRoute{}, false
	}
	var owner string
	route := dynamicRoute{Active: true}
	for i, dst := range []any{&owner, &route.Country, &route.Quality, &route.Session, &route.TTL} {
		if json.Unmarshal(parts[i], dst) != nil {
			return dynamicRoute{}, false
		}
	}
	return route, owner == account
}
func sessionInfo(lease sticky.Lease, profile string, route dynamicRoute) SessionInfo {
	return SessionInfo{ID: lease.ID, Profile: profile, NodeID: lease.NodeID, ExitIP: lease.EgressIP, Generation: lease.Generation, ExpiresAt: time.Unix(0, lease.ExpiryNs), Session: route.Session, Country: route.Country, Quality: route.Quality}
}
func (s *Service) profileService(profile string) (*Service, bool) {
	if profile == "" || (profile == s.profileName || profile == s.profileID) {
		return s, true
	}
	for _, child := range s.profiles {
		if child.profileName == profile || child.profileID == profile {
			return child, true
		}
	}
	return nil, false
}
func (s *Service) Sessions(account, profile string) []SessionInfo {
	service, ok := s.profileService(profile)
	if !ok {
		return []SessionInfo{}
	}
	account = service.clientID(account)
	out := []SessionInfo{}
	now := time.Now().UnixNano()
	for _, lease := range service.sticky.AllLeases() {
		route, owned := leaseRoute(lease.Account, account)
		if owned && lease.ExpiryNs > now {
			out = append(out, sessionInfo(lease, service.profileName, route))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (s *Service) RotateSession(ctx context.Context, account, profile, id string, input RotateSessionInput) (SessionInfo, error) {
	service, ok := s.profileService(profile)
	if !ok {
		return SessionInfo{}, errors.New("listener profile is unavailable")
	}
	account = service.clientID(account)
	if input.IdempotencyKey == "" || len(input.IdempotencyKey) > 128 {
		return SessionInfo{}, errors.New("idempotencyKey must be 1-128 bytes")
	}
	for _, lease := range service.sticky.AllLeases() {
		route, owned := leaseRoute(lease.Account, account)
		if !owned || lease.ID != id {
			continue
		}
		if service.source == nil {
			return SessionInfo{}, ErrNoHealthy
		}
		nodes, err := service.source.HealthyNodes(ctx)
		if err != nil {
			return SessionInfo{}, err
		}
		nodes = service.clientCandidates(ctx, nodes, account)
		view := []sticky.Node{}
		for _, p := range nodes {
			if route.matches(p) {
				view = append(view, sticky.Node{ID: p.ID, EgressIP: p.EgressIP})
			}
		}
		updated, err := service.sticky.Rotate(lease.Account, id, input.Generation, input.IdempotencyKey, view, time.Now().UnixNano())
		if err != nil {
			return SessionInfo{}, err
		}
		return sessionInfo(updated, service.profileName, route), nil
	}
	return SessionInfo{}, sticky.ErrRotateConflict
}

func (s *Service) migrateClientLeases(keys []APIKey) {
	for _, client := range keys {
		if client.ID == "" {
			continue
		}
		for _, lease := range s.sticky.AllLeases() {
			route, owned := leaseRoute(lease.Account, client.Name)
			if !owned {
				continue
			}
			key := client.ID
			if route.Active {
				key = route.accountKey(client.ID)
			}
			s.sticky.MoveAccount(lease.Account, key)
		}
	}
}
