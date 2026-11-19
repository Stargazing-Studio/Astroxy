package ipquality

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// Official PX11 sample dated 2026-10-28; see docs/STARTUP_QUALITY_FIXES_2026-11-10.md.
func TestOfficialIP2ProxySample(t *testing.T) {
	path := os.Getenv("ASTROXY_IP2PROXY_SAMPLE")
	if path == "" {
		t.Skip("set ASTROXY_IP2PROXY_SAMPLE to the official PX11 sample BIN")
	}
	r, err := Open(path)
	require.NoError(t, err)
	defer r.Close()
	require.Equal(t, uint32(2), r.Header().ProductCode)
	evaluator := New()
	evaluator.SetIP2(r)
	for _, tc := range []struct {
		ip, kind, country, asn, org, quality string
		score                                int
	}{
		{"1.1.233.182", "RES", "TH", "23969", "TOT Public Company Limited", TypeProxy, 50},
		{"::ffff:1.1.233.182", "RES", "TH", "23969", "TOT Public Company Limited", TypeProxy, 50},
		{"1.1.233.183", "", "", "", "", TypeUnknown, 0},
		{"2001:470:555::", "DCH", "US", "6939", "Hurricane Electric LLC", TypeDatacenter, 60},
		{"2001:470:555:ffff:ffff:ffff:ffff:ffff", "DCH", "US", "6939", "Hurricane Electric LLC", TypeDatacenter, 60},
		{"2001:470:556::", "", "", "", "", TypeUnknown, 0},
		{"2001:470:2163::", "DCH", "PL", "6939", "Hurricane Electric LLC", TypeDatacenter, 60},
	} {
		t.Run(tc.ip, func(t *testing.T) {
			rec, err := r.Lookup(tc.ip)
			require.NoError(t, err)
			require.Equal(t, tc.kind, rec.ProxyType)
			require.Equal(t, tc.country, rec.CountryCode)
			require.Equal(t, tc.asn, rec.ASN)
			require.Equal(t, tc.org, rec.ASName)
			q := evaluator.Evaluate(context.Background(), tc.ip)
			require.Equal(t, tc.quality, q.Type)
			require.Equal(t, tc.score, q.Score)
		})
	}
}
