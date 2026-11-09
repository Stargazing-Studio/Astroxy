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

// blockingFetcher blocks until its context is done, simulating a source that
// accepts a connection and then stalls forever.
type blockingFetcher struct{}

func (b *blockingFetcher) Fetch(ctx context.Context, _ string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestReviewSourceTimeoutBoundsFetch (R17): the per-source timeout must abort a
// stalled fetch instead of blocking the whole round forever.
func TestReviewSourceTimeoutBoundsFetch(t *testing.T) {
	f := timeoutFetcher{inner: &blockingFetcher{}, timeout: 20 * time.Millisecond}
	_, err := f.Fetch(context.Background(), "https://example.com/review")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// TestReviewManagerAppliesConfiguredSourceTimeout (R17): build() must pass the
// configured TimeoutS through to the source's fetcher, so a stalled source returns
// on its own deadline.
func TestReviewManagerAppliesConfiguredSourceTimeout(t *testing.T) {
	cfg := &config.Config{Sources: []config.SourceConfig{{
		Name: "stall", Type: "listparser", URL: "https://example.com/stall", Enabled: true, TimeoutS: 1,
	}}}
	m, err := NewManager(cfg, &blockingFetcher{})
	require.NoError(t, err)
	srcs := m.Sources()
	require.Len(t, srcs, 1)
	start := time.Now()
	_, err = srcs[0].Fetch(context.Background())
	require.Error(t, err)
	assert.Less(t, time.Since(start), 3*time.Second, "configured source timeout was not applied")
}

// TestReviewSourceTypeFormatMapping (R08): persisted source records use a
// different type/format vocabulary than the Manager adapters; the mapping must
// resolve API-created ("subscription"/"raw") and seeded ("listparser") records
// to a buildable adapter type.
func TestReviewSourceTypeFormatMapping(t *testing.T) {
	cases := []struct{ typ, format, want string }{
		{"subscription", "raw", "listparser"},
		{"subscription", "clash", "clashyaml"},
		{"subscription", "base64", "v2base64"},
		{"subscription", "json", "geonode"},
		{"listparser", "", "listparser"},
		{"clash", "", "clashyaml"},
		{"base64", "", "v2base64"},
		{"list", "auto", "subscription"},
		{"manual", "", "listparser"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, adapterType(c.typ, c.format), "type=%q format=%q", c.typ, c.format)
	}
	got := ConfigFromStoreSources([]store.Source{{Name: "s", URL: "https://e/x", Type: "subscription", Format: "raw", Enabled: true}})
	require.Len(t, got, 1)
	assert.Equal(t, "listparser", got[0].Type)
}

// TestReviewRoundBudgetBoundsTheWholeRound (R17): the aggregate round deadline is
// the sum of the enabled sources' timeouts so a round in which every source times
// out still terminates, and it is 0 (no deadline) when no source is enabled.
func TestReviewRoundBudgetBoundsTheWholeRound(t *testing.T) {
	m, err := NewManager(&config.Config{Sources: []config.SourceConfig{
		{Name: "a", Type: "listparser", URL: "https://e/a", Enabled: true, TimeoutS: 10},
		{Name: "b", Type: "listparser", URL: "https://e/b", Enabled: true, TimeoutS: 20},
		{Name: "off", Type: "listparser", URL: "https://e/c", Enabled: false, TimeoutS: 600},
	}}, &blockingFetcher{})
	require.NoError(t, err)
	assert.Equal(t, 35*time.Second, m.GetRoundBudget(), "disabled sources must not inflate the round budget")

	empty, err := NewManager(&config.Config{}, &blockingFetcher{})
	require.NoError(t, err)
	assert.Zero(t, empty.GetRoundBudget())
}
