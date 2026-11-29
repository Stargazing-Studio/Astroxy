package model

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestDiscoveryDedupPreservesOriginsAndDoesNotMutateSnapshots(t *testing.T) {
	now := time.Now()
	p := Proxy{Host: "proxy.example", Port: 8080, Scheme: "http", SourceID: "one", Source: "One"}
	p.RecordDiscovery("one", "One", now)
	copy := p
	copy.RecordDiscovery("two", "Two", now.Add(time.Minute))
	require.Len(t, p.Discoveries, 1)
	require.Len(t, copy.Discoveries, 2)
	other := Proxy{Host: p.Host, Port: p.Port, Scheme: p.Scheme, SourceID: "three", Source: "Three"}
	out := Deduplicate([]Proxy{p, other, copy})
	require.Len(t, out, 1)
	require.Len(t, out[0].DiscoverySources(), 3)
	copy.RenameDiscovery("one", "renamed", "Renamed")
	require.True(t, copy.DiscoveredBy("renamed"))
	require.True(t, p.DiscoveredBy("one"))
}
