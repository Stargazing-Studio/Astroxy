package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func stores(t *testing.T, fn func(*testing.T, store.Store)) {
	for _, backend := range []string{"memory", "bbolt", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st store.Store
			var err error
			switch backend {
			case "memory":
				st = store.NewMemStore()
			case "bbolt":
				st, err = store.OpenBoltStore(filepath.Join(t.TempDir(), "pool.db"))
			case "sqlite":
				st, err = store.OpenSQLStore("sqlite", filepath.Join(t.TempDir(), "pool.db"))
			}
			require.NoError(t, err)
			defer st.Close()
			fn(t, st)
		})
	}
}
func seed(t *testing.T, st store.Store, n int) {
	for i := 0; i < n; i++ {
		require.NoError(t, st.Save(context.Background(), model.Proxy{ID: fmt.Sprintf("node-%02d", i), Host: "127.0.0.1", Port: 8000 + i, Scheme: "http", Enabled: true}))
	}
}
func response(job Assignment, alive bool) Report {
	r := Report{RunID: job.RunID, LeaseID: job.LeaseID, SourceIP: job.SourceIP}
	for _, w := range job.Work {
		r.Results = append(r.Results, Measurement{NodeID: w.Ref.ID, ConfigHash: w.Ref.Hash, Alive: alive, LatencyMs: 10})
	}
	return r
}

func TestIndependentVantageResultsAndPersistence(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 10)
		svc := New(st)
		a, ta, err := svc.Create(ctx, Agent{Name: "Tokyo", Region: "JP"})
		require.NoError(t, err)
		b, tb, err := svc.Create(ctx, Agent{Name: "Frankfurt", Region: "DE"})
		require.NoError(t, err)
		for i, x := range []struct {
			a         Agent
			token, ip string
		}{{a, ta, "203.0.113.1"}, {b, tb, "203.0.113.2"}} {
			require.NoError(t, svc.Heartbeat(ctx, x.a.ID, x.token, x.ip, "127.0.0.1"))
			run, err := svc.Start(ctx, x.a.ID, nil)
			require.NoError(t, err)
			require.Equal(t, 10, run.Total)
			for n := 0; n < 2; n++ {
				job, err := svc.Claim(ctx, x.a.ID, x.token)
				require.NoError(t, err)
				require.NotEmpty(t, job.Work)
				report := response(job, i == 0)
				require.NoError(t, svc.Report(ctx, x.a.ID, x.token, report))
				require.NoError(t, svc.Report(ctx, x.a.ID, x.token, report))
			}
		}
		records, err := svc.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Len(t, records, 10)
		require.Equal(t, "healthy", records[0].State)
		records, err = svc.Results(ctx, b.ID)
		require.NoError(t, err)
		require.Len(t, records, 10)
		require.Equal(t, "unavailable", records[0].State)
		local, err := st.Get(ctx, "node-00")
		require.NoError(t, err)
		require.False(t, local.Alive)
		require.True(t, local.LastCheck.IsZero())
		var snapshot bytes.Buffer
		require.NoError(t, st.Backup(ctx, &snapshot))
		require.NoError(t, svc.Delete(ctx, a.ID))
		require.NoError(t, st.Restore(ctx, &snapshot))
		restored := New(st)
		records, err = restored.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Len(t, records, 10)
		require.NoError(t, restored.Heartbeat(ctx, a.ID, ta, "203.0.113.1", "127.0.0.1"))
	})
}

func TestLeaseRecoveryStaleConfigAndSourceChange(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		seed(t, st, 2)
		svc := New(st)
		now := time.Now()
		svc.Now = func() time.Time { return now }
		a, token, err := svc.Create(ctx, Agent{Name: "probe", ExpectedIP: "203.0.113.1"})
		require.NoError(t, err)
		require.ErrorIs(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.2", "peer"), ErrSourceIP)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		_, err = svc.Start(ctx, a.ID, nil)
		require.NoError(t, err)
		job, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		other, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.Empty(t, other.Work)
		now = now.Add(LeaseTTL + time.Second)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
		retry, err := svc.Claim(ctx, a.ID, token)
		require.NoError(t, err)
		require.NotEqual(t, job.LeaseID, retry.LeaseID)
		require.ErrorIs(t, svc.Report(ctx, a.ID, token, response(job, true)), ErrLease)
		invalid := response(retry, true)
		invalid.Results[1] = invalid.Results[0]
		require.Error(t, svc.Report(ctx, a.ID, token, invalid))
		p, err := st.Get(ctx, "node-00")
		require.NoError(t, err)
		p.Port = 9000
		require.NoError(t, st.Save(ctx, p))
		require.NoError(t, svc.Report(ctx, a.ID, token, response(retry, true)))
		records, err := svc.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Equal(t, "stale", records[0].State)
		require.Equal(t, "healthy", records[1].State)
		a.ExpectedIP = ""
		require.NoError(t, svc.Update(ctx, a.ID, a))
		require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.3", "peer"))
		records, err = svc.Results(ctx, a.ID)
		require.NoError(t, err)
		require.Equal(t, "stale", records[1].State)
		rotated, err := svc.Rotate(ctx, a.ID)
		require.NoError(t, err)
		require.ErrorIs(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.3", "peer"), ErrUnauthorized)
		require.NoError(t, svc.Heartbeat(ctx, a.ID, rotated, "203.0.113.3", "peer"))
	})
}

func TestProbeTransactionsRollback(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		require.Error(t, st.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
			require.NoError(t, tx.Put("agent/test", []byte(`{"name":"test"}`)))
			return errors.New("rollback")
		}))
		require.NoError(t, st.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
			_, err := tx.Get("agent/test")
			require.ErrorIs(t, err, store.ErrNotFound)
			return nil
		}))
	})
}

func TestSharedSQLClaimHasSingleOwner(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "shared.db")
	one, err := store.OpenSQLStore("sqlite", path)
	require.NoError(t, err)
	defer one.Close()
	two, err := store.OpenSQLStore("sqlite", path)
	require.NoError(t, err)
	defer two.Close()
	seed(t, one, 2)
	s1, s2 := New(one), New(two)
	a, token, err := s1.Create(ctx, Agent{Name: "shared"})
	require.NoError(t, err)
	require.NoError(t, s1.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = s1.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	start := make(chan struct{})
	jobs := make(chan Assignment, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, svc := range []*Service{s1, s2} {
		wg.Add(1)
		go func(svc *Service) {
			defer wg.Done()
			<-start
			job, err := svc.Claim(ctx, a.ID, token)
			jobs <- job
			errs <- err
		}(svc)
	}
	close(start)
	wg.Wait()
	close(jobs)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	owners := 0
	for job := range jobs {
		if len(job.Work) > 0 {
			owners++
		}
	}
	require.Equal(t, 1, owners)
}

func TestRestoringOldBackupRevokesAddedProbes(t *testing.T) {
	stores(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		var snapshot bytes.Buffer
		require.NoError(t, st.Backup(ctx, &snapshot))
		svc := New(st)
		a, token, err := svc.Create(ctx, Agent{Name: "added later"})
		require.NoError(t, err)
		require.NoError(t, st.Restore(ctx, &snapshot))
		require.ErrorIs(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"), ErrUnauthorized)
	})
}

func TestAutomaticSchedulingAndCancellation(t *testing.T) {
	st := store.NewMemStore()
	seed(t, st, 1)
	svc := New(st)
	now := time.Now()
	svc.Now = func() time.Time { return now }
	ctx := context.Background()
	a, token, err := svc.Create(ctx, Agent{Name: "auto", IntervalS: 60})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	require.Len(t, job.Work, 1)
	require.NoError(t, svc.Cancel(ctx, a.ID))
	require.ErrorIs(t, svc.Report(ctx, a.ID, token, response(job, true)), ErrLease)
	wait, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	require.Empty(t, wait.Work)
	now = now.Add(time.Minute)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	next, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	require.NotEqual(t, job.RunID, next.RunID)
	a.Enabled = false
	require.NoError(t, svc.Update(ctx, a.ID, a))
	require.ErrorIs(t, svc.Report(ctx, a.ID, token, response(next, true)), ErrDisabled)
}

func TestChangedProbeTargetAndExpiredResultsAreStale(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	seed(t, st, 1)
	svc := New(st)
	now := time.Now()
	svc.Now = func() time.Time { return now }
	svc.Parameters = Parameters{Targets: []string{"https://target.example/generate_204"}}
	a, token, err := svc.Create(ctx, Agent{Name: "target"})
	require.NoError(t, err)
	require.NoError(t, svc.Heartbeat(ctx, a.ID, token, "203.0.113.1", "peer"))
	_, err = svc.Start(ctx, a.ID, nil)
	require.NoError(t, err)
	job, err := svc.Claim(ctx, a.ID, token)
	require.NoError(t, err)
	require.Equal(t, svc.Parameters, job.Parameters)
	require.NoError(t, svc.Report(ctx, a.ID, token, response(job, true)))
	svc.Parameters.Targets = []string{"https://different.example/generate_204"}
	rows, err := svc.Results(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, "stale", rows[0].State)
	svc.Parameters = job.Parameters
	now = now.Add(ResultTTL + time.Second)
	rows, err = svc.Results(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, "stale", rows[0].State)
}

func TestProbeNamesCountUnicodeCharacters(t *testing.T) {
	require.NoError(t, ValidateAgent(Agent{Name: strings.Repeat("测", 80), Region: strings.Repeat("区", 80)}))
	require.Error(t, ValidateAgent(Agent{Name: strings.Repeat("测", 81)}))
}
