package probe

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

type ResultQuery struct {
	NodeID  string
	Summary bool
}

func decodeResult(raw []byte, summary bool) (Result, error) {
	var result Result
	if !summary {
		err := json.Unmarshal(raw, &result)
		return result, err
	}
	view := struct {
		*Result
		Observation struct{} `json:"observation"`
	}{Result: &result}
	err := json.Unmarshal(raw, &view)
	return result, err
}

func (s *Service) resultNodes(ctx context.Context, nodeID string) ([]model.Proxy, error) {
	if nodeID == "" {
		return s.Store.List(ctx, store.Filter{})
	}
	p, err := s.Store.Get(ctx, nodeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []model.Proxy{p}, nil
}
