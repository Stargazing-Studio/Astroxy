package probe

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func BenchmarkOrderChecks10000(b *testing.B) {
	st, err := store.OpenBoltStore(filepath.Join(b.TempDir(), "pool.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	svc := New(st)
	a := Agent{ID: "agent", SourceIP: "203.0.113.1"}
	refs := make([]Ref, 10000)
	steps := make([]model.ProbeStep, 8)
	for i := range steps {
		steps[i] = model.ProbeStep{Stage: "target", State: "failed", Target: "https://example.test/check", Error: strings.Repeat("timeout ", 64)}
	}
	err = st.ProbeTransaction(context.Background(), true, func(tx store.ProbeTx) error {
		for i := range refs {
			refs[i] = Ref{ID: fmt.Sprintf("node-%05d", i), Hash: "hash"}
			r := Result{Measurement: Measurement{NodeID: refs[i].ID, ConfigHash: "hash", Observation: &model.ProbeObservation{Steps: steps}}, SourceIP: a.SourceIP, CheckedAt: time.Unix(int64(1000000-i), 0)}
			if err := put(tx, "result/"+a.ID+"/"+refs[i].ID, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		err = st.ProbeTransaction(context.Background(), false, func(tx store.ProbeTx) error { return svc.orderChecks(context.Background(), tx, a, refs) })
		if err != nil {
			b.Fatal(err)
		}
	}
}
