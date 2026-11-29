package store

import (
	"bytes"
	"context"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

func BenchmarkNodePageSQLite(b *testing.B) {
	st, err := OpenSQLStore("sqlite", filepath.Join(b.TempDir(), "query.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	ps := make([]model.Proxy, 10000)
	for i := range ps {
		ps[i] = model.Proxy{ID: fmt.Sprintf("%06d", i), Host: "proxy.example", Port: 8080, Scheme: "http", Country: "US", Name: "Node", Enabled: true}
		if i%10 == 0 {
			ps[i].Country = "JP"
		}
	}
	if err := st.BulkSave(context.Background(), ps); err != nil {
		b.Fatal(err)
	}
	for _, f := range []struct {
		name   string
		filter Filter
	}{{"all", Filter{}}, {"country", Filter{Country: "JP"}}} {
		b.Run(f.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				page, err := QueryNodes(context.Background(), st, NodeQuery{Filter: f.filter, Offset: 100, Limit: 50})
				if err != nil || len(page.Items) != 50 {
					b.Fatalf("%v %d", err, len(page.Items))
				}
			}
		})
	}
}

func TestNodeQueryBounds(t *testing.T) {
	_, err := QueryNodes(context.Background(), NewMemStore(), NodeQuery{Limit: 0})
	require.Error(t, err)
}

func TestNodeQueryParityAndRestore(t *testing.T) {
	ctx := context.Background()
	bolt, err := OpenBoltStore(filepath.Join(t.TempDir(), "bolt.db"))
	require.NoError(t, err)
	defer bolt.Close()
	sqlst, err := OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "sqlite.db"))
	require.NoError(t, err)
	defer sqlst.Close()
	for _, st := range []Store{NewMemStore(), bolt, sqlst} {
		defer st.Close()
		ps := []model.Proxy{}
		for i, country := range []string{"US", "us", "uſ", "JP", "", "unknown", "未知"} {
			ps = append(ps, model.Proxy{ID: fmt.Sprintf("%02d", i), Country: country, Scheme: "http", Enabled: i%2 == 0})
		}
		require.NoError(t, st.BulkSave(ctx, ps))
		check := func() {
			for _, f := range []Filter{{}, {Country: "us"}, {Country: "unknown"}, {Country: "未知"}, {Scheme: "http"}, {Country: "JP", Scheme: "http"}, {Search: "US"}, {Enabled: boolPointer(true)}} {
				all, err := st.List(ctx, f)
				require.NoError(t, err)
				for _, desc := range []bool{false, true} {
					want := append([]model.Proxy(nil), all...)
					if desc {
						for i, j := 0, len(want)-1; i < j; i, j = i+1, j-1 {
							want[i], want[j] = want[j], want[i]
						}
					}
					for _, offset := range []int{0, 1, 100} {
						page, err := QueryNodes(ctx, st, NodeQuery{Filter: f, Limit: 2, Offset: offset, Descending: desc})
						require.NoError(t, err)
						require.Equal(t, len(all), page.Total)
						start := min(offset, len(want))
						require.Equal(t, append([]model.Proxy(nil), want[start:start+min(2, len(want)-start)]...), append([]model.Proxy(nil), page.Items...))
					}
				}
			}
		}
		check()
		var backup bytes.Buffer
		require.NoError(t, st.Backup(ctx, &backup))
		require.NoError(t, st.Delete(ctx, "00"))
		require.NoError(t, st.Restore(ctx, &backup))
		check()
	}
	rows, err := sqlst.(*sqlStore).db.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT data FROM proxies WHERE "+queryCountry+" = ? ORDER BY id LIMIT 2", "US")
	require.NoError(t, err)
	defer rows.Close()
	detail := ""
	for rows.Next() {
		var id, parent, unused int
		var plan string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &plan))
		detail += plan
	}
	require.Contains(t, detail, "idx_proxies_country_id")
}

func boolPointer(v bool) *bool { return &v }
