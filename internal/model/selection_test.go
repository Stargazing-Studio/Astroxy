package model

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestSelectionSpecCombinesAlternativesWithinFields(t *testing.T) {
	s := SelectionSpec{Version: 1, Countries: []string{"US", "JP"}, Protocols: []string{"http", "socks5"}, Tags: []string{"team-a", "team-b"}, MaxLatency: 250, MinQuality: 50}
	require.NoError(t, s.Validate())
	p := Proxy{Country: "JP", Scheme: "socks5", Tags: []string{"team-b"}, LatencyMs: 200, IPQualityStatus: "evaluated", IPQualityScore: 70}
	require.True(t, s.Matches(p, time.Now()))
	p.Country = "CN"
	require.False(t, s.Matches(p, time.Now()))
	p.Country = "US"
	p.LatencyMs = 0
	require.False(t, s.Matches(p, time.Now()))
	s.Countries = []string{"us"}
	require.Error(t, s.Validate())
}
