package main

import (
	"context"
	"github.com/Stargazing-Studio/Astroxy/internal/checker"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/nodelock"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func rescoreIPQuality(ctx context.Context, st store.Store, guard *nodelock.Guard, chk *checker.Checker) error {
	nodes, err := st.List(ctx, store.Filter{})
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if node.Alive && node.Enabled {
			ids = append(ids, node.ID)
		}
	}
	for start := 0; start < len(ids); start += 128 {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := func() error {
			guard.Lock()
			defer guard.Unlock()
			current, err := store.GetMany(ctx, st, ids[start:min(start+128, len(ids))])
			if err != nil {
				return err
			}
			updates := make([]model.Proxy, 0, len(current))
			for _, node := range current {
				if !node.Alive || !node.Enabled {
					continue
				}
				chk.ScoreQuality(ctx, &node)
				updates = append(updates, node)
			}
			return st.BulkSave(ctx, updates)
		}()
		if err != nil {
			return err
		}
	}
	return nil
}
