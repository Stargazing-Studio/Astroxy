package entry

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

type connectResult struct {
	node    model.Proxy
	conn    net.Conn
	err     error
	started time.Time
	release func()
}

func (s *Service) hedgeCandidate(ctx context.Context, first model.Proxy, target, account string, failed map[string]struct{}) (model.Proxy, bool) {
	nodes, err := s.source.HealthyNodes(ctx)
	if err != nil {
		return model.Proxy{}, false
	}
	candidates := make([]model.Proxy, 0, len(nodes))
	keepExit := account != "" && (s.snapshotStickyCfg().Enabled || routeFromContext(ctx).Session != "")
	for _, p := range s.feedbackCandidates(ctx, s.clientCandidates(ctx, routeCandidates(ctx, nodes), account), target, account) {
		if keepExit && (first.EgressIP == "" || p.EgressIP != first.EgressIP) {
			continue
		}
		if _, bad := failed[p.ID]; p.ID != first.ID && !bad {
			candidates = append(candidates, p)
		}
	}
	return s.snapshotSelector().Select(candidates)
}

func (s *Service) connectRace(ctx context.Context, f *tcpForwarder, first, second model.Proxy, target string, delay time.Duration, failed map[string]struct{}) (connectResult, int) {
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan connectResult, 2)
	started, received := 0, 0
	launch := func(node model.Proxy) {
		liveAttempt(ctx, node)
		started++
		failed[node.ID] = struct{}{}
		s.changeActiveNode(node.ID, 1)
		s.recorder.IncActive(node.ID)
		var once sync.Once
		release := func() { once.Do(func() { s.changeActiveNode(node.ID, -1); s.recorder.DecActive(node.ID) }) }
		go func() {
			begin := time.Now()
			conn, err := f.dialNode(raceCtx, node, target)
			if err == nil && conn == nil {
				err = errors.New("upstream returned no connection")
			}
			results <- connectResult{node: node, conn: conn, err: err, started: begin, release: release}
		}()
	}
	launch(first)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	var last connectResult
	for {
		select {
		case <-ctx.Done():
			cancel()
			for received < started {
				r := <-results
				received++
				if r.conn != nil {
					r.conn.Close()
				}
				r.release()
			}
			return connectResult{err: ctx.Err()}, started
		case <-timer.C:
			if started == 1 && second.ID != "" {
				launch(second)
			}
		case result := <-results:
			received++
			last = result
			if result.err == nil && result.conn != nil {
				cancel()
				for received < started {
					loser := <-results
					received++
					if loser.conn != nil {
						loser.conn.Close()
					}
					loser.release()
				}
				if ctx.Err() != nil {
					result.conn.Close()
					result.release()
					return connectResult{err: ctx.Err()}, started
				}
				return result, started
			}
			if result.conn != nil {
				result.conn.Close()
			}
			result.release()
			if ctx.Err() == nil && !errors.Is(result.err, context.Canceled) {
				s.recordNodeFailure(result.node, result.err)
			}
			if started == 1 && second.ID != "" {
				launch(second)
			}
			if received == started {
				return last, started
			}
		}
	}
}

func attemptDeadline(total time.Time, remaining, batch int) time.Time {
	budget := time.Until(total)
	if remaining <= batch {
		return total
	}
	return time.Now().Add(budget * time.Duration(batch) / time.Duration(remaining))
}
