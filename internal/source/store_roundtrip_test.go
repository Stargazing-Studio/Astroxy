package source

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// TestConfigFromStoreSourcesCarriesSchemeAndTimeout: a persisted socks5 source
// must keep its Scheme and TimeoutS across the store→config round trip, so a
// SOCKS list source is not re-labeled http (and its SOCKS-only endpoints are
// not dialed as HTTP proxies).
func TestConfigFromStoreSourcesCarriesSchemeAndTimeout(t *testing.T) {
	st := store.NewMemStore()
	require.NoError(t, st.SaveSource(context.Background(), store.Source{
		ID:       store.SourceID("socks-list", "https://example.com/socks"),
		Name:     "socks-list",
		URL:      "https://example.com/socks",
		Type:     "list",
		Format:   "auto",
		Scheme:   "socks5",
		TimeoutS: 12,
		Enabled:  true,
	}))
	srcs, err := st.ListSources(context.Background())
	require.NoError(t, err)
	got := ConfigFromStoreSources(srcs)
	require.Len(t, got, 1)
	assert.Equal(t, "socks5", got[0].Scheme, "persisted scheme dropped in store→config mapping")
	assert.Equal(t, 12, got[0].TimeoutS, "persisted timeout dropped in store→config mapping")
}

// TestSocksSchemeReachesBuiltAdapter: the built adapter must use the persisted
// scheme (socks5) rather than build()'s http default.
func TestSocksSchemeReachesBuiltAdapter(t *testing.T) {
	got := ConfigFromStoreSources([]store.Source{{
		Name: "socks-list", URL: "https://example.com/socks", Type: "list",
		Scheme: "socks5", Enabled: true,
	}})
	m, err := NewManager(&config.Config{Sources: got}, &stubFetcher{})
	require.NoError(t, err)
	srcs := m.Sources()
	require.Len(t, srcs, 1)
	lp, ok := srcs[0].(*ListParser)
	require.True(t, ok, "expected a ListParser adapter")
	assert.Equal(t, "socks5", lp.Scheme, "built adapter fell back to the http scheme")
}

// TestManagerSkipsManualAndEmptyURLSources: the importer's "manual" pseudo-source
// (empty URL) must not become a live fetch source or inflate the round budget,
// while genuinely fetchable records are still built.
func TestManagerSkipsManualAndEmptyURLSources(t *testing.T) {
	srcs := ConfigFromStoreSources([]store.Source{
		{ID: "m", Name: "manual", Type: "manual", Enabled: true},
		{ID: "e", Name: "blank", Type: "list", URL: "   ", Enabled: true},
		{ID: "real", Name: "real", Type: "list", URL: "https://example.com/list", TimeoutS: 10, Enabled: true},
	})
	require.Len(t, srcs, 1)
	assert.Equal(t, "real", srcs[0].Name)

	m, err := NewManager(&config.Config{Sources: srcs}, &stubFetcher{})
	require.NoError(t, err)
	assert.Len(t, m.Sources(), 1)
	assert.Equal(t, 15*time.Second, m.GetRoundBudget(), "manual pseudo-source inflated the round budget")

	onlyManual, err := NewManager(&config.Config{Sources: ConfigFromStoreSources([]store.Source{
		{ID: "m", Name: "manual", Type: "manual", Enabled: true},
	})}, &stubFetcher{})
	require.NoError(t, err)
	assert.Len(t, onlyManual.Sources(), 0)
	assert.Zero(t, onlyManual.GetRoundBudget())
}
