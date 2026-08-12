package entry

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestMatchDomainExact verifies an exact pattern matches only the exact host
// (case-insensitive) and not subdomains.
func TestMatchDomainExact(t *testing.T) {
	assert.True(t, matchDomain("google.com", "google.com"))
	assert.True(t, matchDomain("Google.com", "GOOGLE.com")) // case-insensitive
	assert.False(t, matchDomain("google.com", "www.google.com"))
	assert.False(t, matchDomain("google.com", "notgoogle.com"))
	assert.False(t, matchDomain("google.com", "google.com.evil.com"))
}

// TestMatchDomainWildcard verifies a "*.suffix" pattern matches strict
// subdomains but NOT the bare apex (the operator asked for subdomains only).
func TestMatchDomainWildcard(t *testing.T) {
	assert.True(t, matchDomain("*.google.com", "www.google.com"))
	assert.True(t, matchDomain("*.google.com", "a.b.google.com"))
	assert.False(t, matchDomain("*.google.com", "google.com"), "wildcard must NOT match apex")
	assert.False(t, matchDomain("*.google.com", "notgoogle.com"))
	assert.False(t, matchDomain("*.cn", "cn"), "wildcard *.cn must NOT match bare cn")
	assert.True(t, matchDomain("*.cn", "example.cn"))
	assert.True(t, matchDomain("*.cn", "a.b.cn"))
}

// TestMatchDomainStar verifies "*" matches any domain (but callers filter IPs
// first).
func TestMatchDomainStar(t *testing.T) {
	assert.True(t, matchDomain("*", "example.com"))
	assert.True(t, matchDomain("*", "anything.bar"))
}

// TestMatchDomainEmpty verifies an empty pattern matches nothing.
func TestMatchDomainEmpty(t *testing.T) {
	assert.False(t, matchDomain("", "example.com"))
	assert.False(t, matchDomain("  ", "example.com"))
	assert.False(t, matchDomain("example.com", ""))
}

// TestResolveProxy verifies the default action is proxy when no rule matches.
func TestResolveProxy(t *testing.T) {
	e := newRuleEngine(nil)
	action, target := e.resolve("example.com")
	assert.Equal(t, RuleActionProxy, action)
	assert.Empty(t, target)
}

// TestResolveReject verifies a reject rule returns reject.
func TestResolveReject(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "banned.example", Action: RuleActionReject},
	})
	action, _ := e.resolve("banned.example")
	assert.Equal(t, RuleActionReject, action)
}

// TestResolveDirect verifies a direct rule returns direct.
func TestResolveDirect(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "*.cn", Action: RuleActionDirect},
	})
	action, _ := e.resolve("example.cn")
	assert.Equal(t, RuleActionDirect, action)
}

// TestResolveProxyWithTarget verifies a proxy rule with a Target surfaces it.
func TestResolveProxyWithTarget(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "google.com", Action: RuleActionProxy, Target: "node-hk-1"},
	})
	action, target := e.resolve("google.com")
	assert.Equal(t, RuleActionProxy, action)
	assert.Equal(t, "node-hk-1", target)
}

// TestResolveFirstMatchWins verifies rules are consulted in order and the first
// matching rule wins.
func TestResolveFirstMatchWins(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "*.cn", Action: RuleActionReject},       // first
		{Match: "example.cn", Action: RuleActionDirect}, // shadowed
	})
	action, _ := e.resolve("example.cn")
	assert.Equal(t, RuleActionReject, action, "first match should win")
}

// TestResolveIPLiteralNeverMatches verifies an IP-literal target falls through
// to the default proxy action, even when a "*" rule exists.
func TestResolveIPLiteralNeverMatches(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "*", Action: RuleActionReject},
	})
	action, _ := e.resolve("127.0.0.1")
	assert.Equal(t, RuleActionProxy, action, "IP literal must NOT match any rule")
	action, _ = e.resolve("8.8.8.8")
	assert.Equal(t, RuleActionProxy, action)
}

// TestResolveEmptyHost returns the default action.
func TestResolveEmptyHost(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "*", Action: RuleActionReject},
	})
	action, _ := e.resolve("")
	assert.Equal(t, RuleActionProxy, action)
}

// TestResolveMissingActionDefaultsProxy verifies a rule with an empty Action
// falls through to proxy (the zero-value behaviour).
func TestResolveMissingActionDefaultsProxy(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "example.com"}, // no Action
	})
	action, _ := e.resolve("example.com")
	assert.Equal(t, RuleActionProxy, action)
}

// TestRuleEngineUpdate verifies Update swaps the rule set atomically.
func TestRuleEngineUpdate(t *testing.T) {
	e := newRuleEngine([]RuleConfig{
		{Match: "example.com", Action: RuleActionReject},
	})
	// Before update: reject.
	action, _ := e.resolve("example.com")
	assert.Equal(t, RuleActionReject, action)
	// After update: direct.
	e.Update([]RuleConfig{
		{Match: "example.com", Action: RuleActionDirect},
	})
	action, _ = e.resolve("example.com")
	assert.Equal(t, RuleActionDirect, action)
}

// TestUpdateRulesService verifies the Service-level UpdateRules replaces the
// engine pointer and subsequent connections see the new rules.
func TestUpdateRulesService(t *testing.T) {
	svc := New(Config{Rules: []RuleConfig{{Match: "example.com", Action: RuleActionReject}}}, &stubSource{})
	action, _ := svc.resolveRule("example.com")
	assert.Equal(t, RuleActionReject, action)

	svc.UpdateRules([]RuleConfig{{Match: "example.com", Action: RuleActionDirect}})
	action, _ = svc.resolveRule("example.com")
	assert.Equal(t, RuleActionDirect, action)
}

// TestMatchDomainCaseInsensitiveLowercasesPattern verifies the comparison is
// case-insensitive on both sides.
func TestMatchDomainCaseInsensitiveLowercasesPattern(t *testing.T) {
	assert.True(t, matchDomain("*.GOOGLE.com", "WWW.google.COM"))
	assert.True(t, matchDomain("Google.com", "google.com"))
}
