package ipquality

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParsePrefixSet(t *testing.T) {
	body := strings.NewReader(
		"# comment\n" +
			"1.2.3.4\n" +
			"10.0.0.0/8\n" +
			"  192.168.1.0/24   # inline comment\n" +
			"\n" +
			"not-an-ip\n" +
			"2001:db8::/32\n" +
			"10.0.0.0/8\n", // duplicate
	)
	s := parsePrefixSet(body)
	// 4 unique prefixes: 1.2.3.4/32, 10.0.0.0/8, 192.168.1.0/24, 2001:db8::/32.
	assert.Equal(t, 4, s.len(), "expected 4 unique prefixes, got %d", s.len())
	assert.True(t, s.contains(netip.MustParseAddr("1.2.3.4")), "1.2.3.4 should be in set")
	assert.True(t, s.contains(netip.MustParseAddr("10.5.6.7")), "10.5.6.7 inside 10.0.0.0/8")
	assert.True(t, s.contains(netip.MustParseAddr("192.168.1.99")), "192.168.1.99 inside /24")
	assert.True(t, s.contains(netip.MustParseAddr("2001:db8::1")), "v6 inside /32")
	assert.False(t, s.contains(netip.MustParseAddr("8.8.8.8")))
	assert.False(t, s.contains(netip.MustParseAddr("172.16.0.1")))
}

func TestParsePrefixSetEmpty(t *testing.T) {
	s := parsePrefixSet(strings.NewReader("# only a comment\n"))
	assert.Equal(t, 0, s.len())
	assert.False(t, s.contains(netip.MustParseAddr("1.2.3.4")))
}

func TestIsDatacenterASN(t *testing.T) {
	cases := map[string]bool{
		"AS-CHOOPA":             true,
		"Hetzner Online GmbH":   true,
		"Amazon.com, Inc.":      true,
		"OVH SAS":               true,
		"DigitalOcean LLC":      true,
		"Google LLC":            true,
		"Microsoft Corporation": true,
		"Cloudflare, Inc.":      true,
		"Contabo GmbH":          true,
		// residential ISPs — must NOT match.
		"Comcast Cable Communications, LLC": false,
		"Deutsche Telekom AG":               false,
		"China Telecom":                     false,
		"AT&T Services":                     false,
		"":                                  false,
	}
	for org, want := range cases {
		t.Run(org, func(t *testing.T) { assert.Equal(t, want, isDatacenterASN(org)) })
	}
}

func TestEvaluateNoSources(t *testing.T) {
	e := New()
	q := e.Evaluate(context.Background(), "1.2.3.4")
	assert.Equal(t, 0, q.Score)
	assert.Equal(t, TypeUnknown, q.Type)
	assert.False(t, e.Enabled())
}

func TestEvaluateVPNAndTor(t *testing.T) {
	// No ASN reader loaded; only CIDR sets. A VPN hit overrides the residential
	// baseline; a Tor hit overrides the VPN.
	e := New()
	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	e.SetTor(parsePrefixSet(strings.NewReader("203.0.113.5\n")))

	vpn := e.Evaluate(context.Background(), "10.4.5.6")
	assert.Equal(t, TypeVPN, vpn.Type)
	assert.Equal(t, 30, vpn.Score)

	tor := e.Evaluate(context.Background(), "203.0.113.5")
	assert.Equal(t, TypeTor, tor.Type)
	assert.Equal(t, 15, tor.Score)

	res := e.Evaluate(context.Background(), "8.8.8.8")
	assert.Equal(t, TypeResidential, res.Type)
	assert.Equal(t, 100, res.Score)
	assert.True(t, e.Enabled())
}
