package importer

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func BenchmarkImportExistingLookup(b *testing.B) {
	ctx := context.Background()
	st, err := store.OpenBoltStore(filepath.Join(b.TempDir(), "pool.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	ps := make([]model.Proxy, 10000)
	for i := range ps {
		ps[i] = model.Proxy{Host: fmt.Sprintf("proxy-%05d.example", i), Scheme: "http", Port: 8080, Enabled: true}
		ps[i].ID = model.ProxyIdentity(ps[i])
	}
	if err := st.BulkSave(ctx, ps); err != nil {
		b.Fatal(err)
	}
	ids := make([]string, 100)
	for i := range ids {
		ids[i] = ps[i*100].ID
	}
	for _, method := range []string{"full_pool", "batch_ids"} {
		b.Run(method, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if method == "full_pool" {
					if _, err := st.List(ctx, store.Filter{}); err != nil {
						b.Fatal(err)
					}
				} else {
					if _, err := store.GetMany(ctx, st, ids); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
