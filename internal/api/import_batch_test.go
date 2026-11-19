package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type selectionScheduler struct {
	*fakeScheduler
	selected []string
}

func (s *selectionScheduler) TriggerCheckNodes(_ context.Context, ids []string) (string, error) {
	s.selected = ids
	return "selected-job", nil
}

func TestImportSelectionListExportAndCheck(t *testing.T) {
	s, st, fake, _ := newServer(t)
	seed(t, st)
	tok := loginOK(t, s)
	scoped := &selectionScheduler{fakeScheduler: fake}
	s.sched = scoped
	w := do(s, "POST", "/api/import", tok, []byte(`{"content":"http://import.example:8080\nhttp://import.example:8080\nsocks5://import.example:1080","format":"raw"}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var imported struct {
		BatchID             string
		NodeIDs             []string
		Imported, Duplicate int
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &imported))
	require.Len(t, imported.NodeIDs, 2)
	require.Equal(t, 1, imported.Duplicate)
	require.NotEmpty(t, imported.BatchID)
	w = do(s, "GET", "/api/nodes?batch="+imported.BatchID+"&size=1&page=2", tok, nil)
	require.Equal(t, 200, w.Code, w.Body.String())
	var page struct {
		Total int
		Items []nodeDTO
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Equal(t, 2, page.Total)
	require.Len(t, page.Items, 1)
	w = do(s, "GET", "/api/nodes/export?batch="+imported.BatchID+"&format=plain&protocol=SOCKS5", tok, nil)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "socks5://import.example:1080")
	require.NotContains(t, w.Body.String(), "http://")
	w = do(s, "POST", "/api/check?batch="+imported.BatchID, tok, nil)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, imported.NodeIDs, scoped.selected)
	require.Zero(t, fake.checkCalls)
	for _, route := range []string{"/api/nodes?batch=gone", "/api/nodes/export?batch=gone", "/api/check?batch=gone"} {
		method := "GET"
		if route == "/api/check?batch=gone" {
			method = "POST"
		}
		w = do(s, method, route, tok, nil)
		require.Equal(t, 410, w.Code)
	}
}

func TestImportBatchExpiryAndEviction(t *testing.T) {
	var cache importBatchCache
	now := time.Now()
	first := cache.add([]string{"first"}, now)
	ids, err := cache.get(first, now)
	require.NoError(t, err)
	ids[0] = "mutated"
	ids, err = cache.get(first, now)
	require.NoError(t, err)
	require.Equal(t, []string{"first"}, ids)
	for i := 1; i <= 32; i++ {
		cache.add([]string{"later"}, now.Add(time.Duration(i)*time.Second))
	}
	_, err = cache.get(first, now.Add(time.Minute))
	require.ErrorIs(t, err, errImportBatchGone)
	last := cache.add([]string{"last"}, now)
	_, err = cache.get(last, now.Add(24*time.Hour))
	require.ErrorIs(t, err, errImportBatchGone)
}
