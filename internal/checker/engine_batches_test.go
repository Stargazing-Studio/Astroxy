package checker

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

type plannedEngine struct{ prepared, released int }

func (e *plannedEngine) Supports(model.Proxy) bool { return true }
func (e *plannedEngine) Dial(context.Context, model.Proxy, string) (net.Conn, error) {
	return nil, errors.New("unused")
}
func (e *plannedEngine) CheckGroups(ps []model.Proxy) [][]model.Proxy {
	return [][]model.Proxy{ps[:1], ps[1:]}
}
func (e *plannedEngine) PrepareChecks(ctx context.Context, ps []model.Proxy) (context.Context, []model.Proxy, func()) {
	e.prepared++
	return ctx, ps[:1], func() { e.released++ }
}

func TestPreparedCheckStopsFollowingGroupsOnWritebackError(t *testing.T) {
	e := &plannedEngine{}
	c := New(1, 1, "https://target.example", 1, WithDialer(&stubDialer{}), WithDoer(&stubDoer{}), WithEngine(e))
	ps := []model.Proxy{{ID: "one", Scheme: "http", Host: "one.example", Port: 80}, {ID: "two", Scheme: "http", Host: "two.example", Port: 80}}
	calls := 0
	result := c.CheckWithProgress(context.Background(), ps, func([]model.Proxy) error { calls++; return errors.New("write failed") }, 1)
	require.Len(t, result, 1)
	require.Equal(t, 1, calls)
	require.Equal(t, 1, e.prepared)
	require.Equal(t, 1, e.released)
}

func TestPartialPreparationStillChecksEveryNode(t *testing.T) {
	e := &plannedEngine{}
	c := New(1, 1, "https://target.example", 1, WithDialer(&stubDialer{}), WithDoer(&stubDoer{}), WithEngine(e))
	ps := []model.Proxy{{ID: "one", Scheme: "http", Host: "one.example", Port: 80}, {ID: "two", Scheme: "http", Host: "two.example", Port: 80}, {ID: "three", Scheme: "http", Host: "three.example", Port: 80}}
	result := c.Check(context.Background(), ps)
	require.Len(t, result, 3)
	require.Equal(t, 3, e.prepared)
	require.Equal(t, e.prepared, e.released)
}
