package outboundengine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
)

type checkCandidatesKey struct{}
type preparedCheckKey struct{}
type preparedCheck struct {
	batch *batch
	user  string
	err   error
}

func (e *Engine) CheckGroups(nodes []model.Proxy) [][]model.Proxy {
	byCore := map[string][]model.Proxy{}
	for _, p := range nodes {
		kind := ""
		if !proxydial.Forwardable(p) {
			kind = e.backend(p)
		}
		byCore[kind] = append(byCore[kind], p)
	}
	groups := [][]model.Proxy{}
	if len(byCore[""]) > 0 {
		groups = append(groups, byCore[""])
	}
	for _, kind := range []string{"sing-box", "xray"} {
		for nodes := byCore[kind]; len(nodes) > 0; {
			n := min(len(nodes), e.config.BatchSize)
			groups = append(groups, nodes[:n])
			nodes = nodes[n:]
		}
	}
	return groups
}

// Prepare outside target timeouts; pin processes until every check phase finishes.
func (e *Engine) PrepareChecks(ctx context.Context, nodes []model.Proxy) (context.Context, []model.Proxy, func()) {
	prepared := map[string]preparedCheck{}
	pinned := []*batch{}
	batchCtx := context.WithValue(ctx, checkCandidatesKey{}, nodes)
	for _, p := range nodes {
		if ctx.Err() != nil {
			break
		}
		key := model.ConfigHashOf(p)
		if _, ok := prepared[key]; ok || proxydial.Forwardable(p) || !e.Supports(p) {
			continue
		}
		attempt, cancel := context.WithTimeout(batchCtx, 10*time.Second)
		select {
		case e.gate <- struct{}{}:
		case <-attempt.Done():
			prepared[key] = preparedCheck{err: proxydial.ErrEngineUnavailable}
			cancel()
			continue
		}
		b, user, err := e.acquire(attempt, p)
		<-e.gate
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, netguard.ErrDNSUnavailable) {
				err = fmt.Errorf("%w: core preparation timed out", proxydial.ErrEngineUnavailable)
			}
			prepared[key] = preparedCheck{err: err}
			continue
		}
		pinned = append(pinned, b)
		for hash, username := range b.nodes {
			prepared[hash] = preparedCheck{batch: b, user: username}
		}
		prepared[key] = preparedCheck{batch: b, user: user}
		break
	}
	ready := make([]model.Proxy, 0, len(nodes))
	for _, p := range nodes {
		if _, ok := prepared[model.ConfigHashOf(p)]; ok || proxydial.Forwardable(p) || !e.Supports(p) {
			ready = append(ready, p)
		}
	}
	return context.WithValue(ctx, preparedCheckKey{}, prepared), ready, func() {
		e.mu.Lock()
		for _, b := range pinned {
			b.refs--
		}
		e.mu.Unlock()
	}
}
