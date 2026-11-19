package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func BenchmarkRegionalRead(b *testing.B) {
	ctx := context.Background()
	st, err := store.OpenBoltStore(filepath.Join(b.TempDir(), "pool.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	svc := New(st)
	now := time.Now()
	svc.Now = func() time.Time { return now }
	nodes := make([]model.Proxy, 2000)
	for i := range nodes {
		nodes[i] = model.Proxy{ID: fmt.Sprintf("node-%05d", i), Host: "proxy.example", Port: 8080, Scheme: "http", Enabled: true}
	}
	if err := st.BulkSave(ctx, nodes); err != nil {
		b.Fatal(err)
	}
	steps := make([]model.ProbeStep, 8)
	for i := range steps {
		steps[i] = model.ProbeStep{Stage: "target", State: "failed", Target: "https://example.test/check", Error: strings.Repeat("timeout ", 64)}
	}
	err = st.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		for i := 0; i < 3; i++ {
			a := Agent{ID: fmt.Sprint(i), Enabled: true, SourceIP: "203.0.113.1", LastSeen: now}
			if err := put(tx, "agent/"+a.ID, identity{Agent: a}); err != nil {
				return err
			}
			for _, p := range nodes {
				r := Result{Measurement: Measurement{NodeID: p.ID, ConfigHash: model.ConfigHashOf(p), Alive: true, LatencyMs: 20, Observation: &model.ProbeObservation{Steps: steps}}, AgentID: a.ID, SourceIP: a.SourceIP, CheckedAt: now, ExpiresAt: now.Add(ResultTTL), State: "healthy"}
				if err := put(tx, "result/"+a.ID+"/"+p.ID, r); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	for _, summary := range []bool{false, true} {
		label := ""
		if summary {
			label = "Summary"
		}
		b.Run("Matrix"+label, func(b *testing.B) {
			b.ReportAllocs()
			var payload []byte
			for b.Loop() {
				_, rows, err := svc.QueryMatrix(ctx, ResultQuery{Summary: summary})
				if err != nil {
					b.Fatal(err)
				}
				payload, err = json.Marshal(rows[:25])
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(payload)), "page-B")
		})
		b.Run("Results"+label, func(b *testing.B) {
			b.ReportAllocs()
			var payload []byte
			for b.Loop() {
				rows, err := svc.QueryResults(ctx, "0", ResultQuery{Summary: summary})
				if err != nil {
					b.Fatal(err)
				}
				payload, err = json.Marshal(rows[:25])
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(payload)), "page-B")
		})
	}
}
