package probe

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func (s *Service) orderChecks(ctx context.Context, tx store.ProbeTx, a Agent, refs []Ref) error {
	ages := make(map[string]time.Time, len(refs))
	hashes := make(map[string]string, len(refs))
	for _, ref := range refs {
		hashes[ref.ID] = ref.Hash
	}
	parameters := s.parameters(a)
	err := store.WalkProbes(ctx, tx, "result/"+a.ID+"/", func(_ string, raw []byte) error {
		var r struct {
			NodeID     string     `json:"node_id"`
			ConfigHash string     `json:"config_hash"`
			SourceIP   string     `json:"source_ip"`
			CheckedAt  time.Time  `json:"checked_at"`
			Parameters Parameters `json:"parameters"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if hash, ok := hashes[r.NodeID]; ok && r.ConfigHash == hash && r.SourceIP == a.SourceIP && r.Parameters.Equivalent(parameters) {
			ages[r.NodeID] = r.CheckedAt
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(refs, func(i, j int) bool {
		a, b := ages[refs[i].ID], ages[refs[j].ID]
		if a.Equal(b) {
			return refs[i].ID < refs[j].ID
		}
		return a.Before(b)
	})
	return nil
}

type RunPace struct {
	ProcessedPerSecond float64 `json:"processed_per_second"`
	EstimatedTotalS    int64   `json:"estimated_total_s"`
	RemainingS         int64   `json:"remaining_s"`
	FreshnessWindowS   int64   `json:"freshness_window_s"`
	CoverageLimited    bool    `json:"coverage_limited"`
}

func runPace(r Run, a Agent, now time.Time) *RunPace {
	if r.Total <= 0 || r.Done <= 0 || r.StartedAt.IsZero() || r.State == "cancelled" {
		return nil
	}
	end := now
	if r.State == "complete" {
		end = r.FinishedAt
	} else if !a.Enabled || a.Status != "online" {
		return nil
	}
	elapsed := end.Sub(r.StartedAt).Seconds()
	if elapsed < 5 {
		return nil
	}
	rate := float64(r.Done) / elapsed
	total := int64(math.Ceil(float64(r.Total) / rate))
	remaining := int64(math.Ceil(float64(max(0, r.Total-r.Done)) / rate))
	window := int64(max(ResultTTL, 2*time.Duration(a.IntervalS)*time.Second) / time.Second)
	return &RunPace{ProcessedPerSecond: rate, EstimatedTotalS: total, RemainingS: remaining, FreshnessWindowS: window, CoverageLimited: total > window}
}
