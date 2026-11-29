package config

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

type ClientPolicy struct {
	Disabled              bool                `json:"disabled" yaml:"disabled"`
	ExpiresAt             *time.Time          `json:"expiresAt,omitempty" yaml:"expires_at,omitempty"`
	Operations            []string            `json:"operations" yaml:"operations"`
	Selection             model.SelectionSpec `json:"selection" yaml:"selection"`
	GroupID               string              `json:"groupId,omitempty" yaml:"group_id,omitempty"`
	BlockedDomains        []string            `json:"blockedDomains,omitempty" yaml:"blocked_domains,omitempty"`
	MaxConnections        int                 `json:"maxConnections" yaml:"max_connections"`
	MaxNetworkConnections int                 `json:"maxNetworkConnections" yaml:"max_network_connections"`
	QuotaBytes            *uint64             `json:"quotaBytes,omitempty" yaml:"quota_bytes,omitempty"`
	PeriodStart           time.Time           `json:"periodStart" yaml:"period_start"`
	PeriodDays            int                 `json:"periodDays" yaml:"period_days"`
	BytesPerSecond        uint64              `json:"bytesPerSecond" yaml:"bytes_per_second"`
}

func (p *ClientPolicy) Allows(operation string, now time.Time) bool {
	return p == nil || !p.Disabled && (p.ExpiresAt == nil || now.Before(*p.ExpiresAt)) && (p.Operations == nil || slices.Contains(p.Operations, operation))
}
func (p *ClientPolicy) TargetAllowed(host string) bool {
	if p == nil {
		return true
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, pattern := range p.BlockedDomains {
		pattern = strings.ToLower(pattern)
		if host == pattern {
			return false
		}
		if base, ok := strings.CutPrefix(pattern, "*."); ok && strings.HasSuffix(host, "."+base) {
			return false
		}
	}
	return true
}
func (p *ClientPolicy) Validate() error {
	if p == nil {
		return nil
	}
	for _, op := range p.Operations {
		if !slices.Contains([]string{"entry", "distribute", "feedback", "sessions"}, op) {
			return errors.New("unknown client operation")
		}
	}
	if p.MaxConnections < 0 || p.MaxConnections > 100000 || p.MaxNetworkConnections < 0 || p.MaxNetworkConnections > 100000 {
		return errors.New("connection limits must be 0-100000")
	}
	if p.PeriodDays < 0 || p.PeriodDays > 366 || (p.PeriodDays > 0 && p.PeriodStart.IsZero()) {
		return errors.New("recurring quota needs a UTC period start and 1-366 days")
	}
	if p.QuotaBytes != nil && p.PeriodStart.IsZero() {
		return errors.New("quota needs a period start")
	}
	if len(p.GroupID) > 80 || strings.ContainsAny(p.GroupID, "/\x00\r\n") {
		return errors.New("invalid client group")
	}
	if len(p.BlockedDomains) > 256 {
		return errors.New("at most 256 blocked domains")
	}
	for _, host := range p.BlockedDomains {
		host = strings.TrimPrefix(host, "*.")
		if host == "" || len(host) > 253 || strings.ContainsAny(host, " *:/@?#\r\n\x00") {
			return errors.New("blocked domains must be exact names or *.suffix")
		}
	}
	if err := p.Selection.Validate(); err != nil {
		return err
	}
	if p.Selection.ProbeView != "" || p.Selection.Capability != "" {
		return errors.New("client selection uses local health; use a business group for a probe view")
	}
	return nil
}
func (k APIKeyConfig) Matches(presented string) bool {
	if presented == "" {
		return false
	}
	if k.KeyHash != "" {
		sum := sha256.Sum256([]byte(presented))
		expected, err := hex.DecodeString(k.KeyHash)
		return err == nil && subtle.ConstantTimeCompare(sum[:], expected) == 1
	}
	return subtle.ConstantTimeCompare([]byte(k.Key), []byte(presented)) == 1
}
func (k APIKeyConfig) ValidateCredential() error {
	if k.Key == "" && k.KeyHash == "" {
		return errors.New("key or key_hash is required")
	}
	if k.Key != "" && k.KeyHash != "" {
		return errors.New("use either key or key_hash")
	}
	if k.KeyHash != "" {
		b, err := hex.DecodeString(k.KeyHash)
		if err != nil || len(b) != 32 {
			return errors.New("invalid key hash")
		}
	}
	return k.Policy.Validate()
}
