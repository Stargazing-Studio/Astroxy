package api

import (
	"context"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReviewSourceCRUDUpdatesManager (R08): a Sources CRUD operation must update
// the live fetch manager, so a created source enters the periodic/manual fetch
// set and a disabled source leaves it. The store is the source of truth the
// manager rebuilds from.
func TestReviewSourceCRUDUpdatesManager(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		s, _, _, a := newServer(t)
		fetcher := source.NewHTTPFetcher("review")
		mgr, err := source.NewManager(s.cfg, fetcher)
		require.NoError(t, err)
		s.sourceMgr, s.sourceFetch = mgr, fetcher
		tok, _ := issueTestSession(t, s, a, "review", "admin")
		w := do(s, "POST", "/api/sources", tok, []byte(`{"name":"review-source","url":"https://example.com/review","format":"raw","enabled":true}`))
		require.Equal(t, 201, w.Code)
		assert.Len(t, mgr.Sources(), 1, "created source absent from live manager")
		_, err = mgr.FetchSource(context.Background(), store.SourceID("review-source", "https://example.com/review"))
		assert.NotErrorIs(t, err, store.ErrSourceNotFound, "manual refresh cannot resolve newly created source")
	})
	t.Run("disable", func(t *testing.T) {
		s, st, _, a := newServer(t)
		s.cfg.Sources = []config.SourceConfig{{Name: "review-source", Type: "listparser", URL: "https://example.com/review", Enabled: true}}
		fetcher := source.NewHTTPFetcher("review")
		mgr, err := source.NewManager(s.cfg, fetcher)
		require.NoError(t, err)
		s.sourceMgr, s.sourceFetch = mgr, fetcher
		id := store.SourceID("review-source", "https://example.com/review")
		require.NoError(t, st.SaveSource(context.Background(), store.Source{ID: id, Name: "review-source", URL: "https://example.com/review", Enabled: true}))
		tok, _ := issueTestSession(t, s, a, "review", "admin")
		w := do(s, "PUT", "/api/sources/"+id, tok, []byte(`{"enabled":false}`))
		require.Equal(t, 200, w.Code)
		assert.Empty(t, mgr.Sources(), "disabled source remains in periodic fetch set")
	})
}
