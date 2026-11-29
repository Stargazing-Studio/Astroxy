package store

import (
	"context"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"sort"
)

type NodeQuery struct {
	PinnedFirst bool
	Filter      Filter
	Offset      int
	Limit       int
	Descending  bool
}
type NodePage struct {
	Items []model.Proxy
	Total int
}

func QueryNodes(ctx context.Context, st Store, q NodeQuery) (NodePage, error) {
	if q.Offset < 0 || q.Limit < 1 || q.Limit > 1000 {
		return NodePage{}, fmt.Errorf("invalid node page bounds")
	}
	if reader, ok := st.(interface {
		queryNodes(context.Context, NodeQuery) (NodePage, bool, error)
	}); ok {
		page, handled, err := reader.queryNodes(ctx, q)
		if handled || err != nil {
			return page, err
		}
	}
	nodes, err := st.List(ctx, q.Filter)
	if err != nil {
		return NodePage{}, err
	}
	if q.Descending {
		for i, j := 0, len(nodes)-1; i < j; i, j = i+1, j-1 {
			nodes[i], nodes[j] = nodes[j], nodes[i]
		}
	}
	if q.PinnedFirst {
		sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Pinned && !nodes[j].Pinned })
	}
	start := min(q.Offset, len(nodes))
	end := start + min(q.Limit, len(nodes)-start)
	return NodePage{Items: nodes[start:end], Total: len(nodes)}, nil
}
