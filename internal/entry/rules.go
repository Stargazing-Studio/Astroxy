// This file implements the domain-routing rule engine consulted by the entry
// listener before forwarding a connection. Rules are ordered and the first match
// wins; an unmatched (or IP-literal) target falls through to the default
// "proxy" action. Matching supports exact, wildcard ("*.google.com"), and
// catch-all ("*") patterns; see matchDomain for the semantics.
package entry

import (
	"net"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
)

// Rule action values. The zero value (empty string) is treated as "proxy" so a
// rule with a missing Action falls through to the default forwarding behaviour
// rather than refusing traffic.
const (
	RuleActionProxy  = "proxy"
	RuleActionDirect = "direct"
	RuleActionReject = "reject"
)

// RuleConfig is the config-layer rule definition re-exported for the entry
// package so callers don't need to import config directly.
type RuleConfig = config.RuleConfig

// ruleEngine resolves a target host to a routing action. It is safe to read
// concurrently after construction (the rule slice is never mutated in place;
// Update replaces the slice under the Service mutex so live reloads are
// lock-free for readers that have already fetched the slice). The rules are
// consulted in order and the first match wins; an empty engine (or a host that
// matches nothing) returns the default "proxy" action.
//
// Matching semantics:
//   - exact match ("google.com" matches only "google.com")
//   - wildcard match ("*.cn" matches "example.cn" and "a.b.cn"; "*.google.com"
//     matches "www.google.com" but NOT "google.com")
//   - case-insensitive (hostnames are)
//   - an IP-literal target never matches a rule (rules are domain-only); the
//     default "proxy" action applies so IP targets still work through the pool
type ruleEngine struct {
	rules []RuleConfig
}

// newRuleEngine builds a rule engine from a config rule list. The slice is
// copied so later mutations to the caller's slice do not affect the engine.
func newRuleEngine(rules []RuleConfig) *ruleEngine {
	cp := make([]RuleConfig, len(rules))
	copy(cp, rules)
	return &ruleEngine{rules: cp}
}

// Update replaces the engine's rule set atomically. It is safe to call while
// connections are in flight: readers fetch the engine pointer once per
// connection under the Service mutex, so an Update swaps in a new slice
// without disturbing in-progress reads.
func (e *ruleEngine) Update(rules []RuleConfig) {
	cp := make([]RuleConfig, len(rules))
	copy(cp, rules)
	e.rules = cp
}

// resolve returns the action to take for host. host is the target hostname
// (without port). It returns RuleActionProxy as the default when no rule
// matches.
func (e *ruleEngine) resolve(host string) (action, target string) {
	action, target, _ = e.explain(host)
	return
}

func (e *ruleEngine) explain(host string) (action, target, match string) {
	// IP literals never match domain rules — a rule like "*.cn" must not match
	// an IP target even if it happens to resolve to a .cn domain (the rule is
	// about the literal host the client asked for, not the resolved IP).
	if net.ParseIP(host) != nil {
		return RuleActionProxy, "", ""
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return RuleActionProxy, "", ""
	}
	for _, r := range e.rules {
		if matchDomain(r.Match, host) {
			act := r.Action
			if act == "" {
				act = RuleActionProxy
			}
			return act, r.Target, r.Match
		}
	}
	return RuleActionProxy, "", ""
}

// matchDomain reports whether pattern matches host. Both are lower-cased
// before comparison. Pattern forms:
//   - "google.com": exact match (host must equal "google.com")
//   - "*.google.com": matches any strict subdomain ("www.google.com",
//     "a.b.google.com") but NOT the bare apex "google.com"
//   - "*": matches any domain (but not an IP literal — callers filter IPs first)
//
// A pattern with no wildcard prefix is treated as exact. A pattern with the
// "*." prefix requires at least one label before the suffix; "*.google.com"
// must not match "google.com" (that would make the apex silently routable
// when the operator asked for subdomains only).
func matchDomain(pattern, host string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	host = strings.ToLower(strings.TrimSpace(host))
	if pattern == "" {
		return false
	}
	if pattern == "*" {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[2:] // "google.com" for "*.google.com"
		if host == suffix {
			// "*.google.com" must NOT match the apex "google.com".
			return false
		}
		// The host must end with ".google.com" so "www.google.com" matches but
		// "notgoogle.com" does not.
		return strings.HasSuffix(host, "."+suffix)
	}
	// Exact match.
	return host == pattern
}
