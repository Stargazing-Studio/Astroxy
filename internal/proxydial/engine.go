package proxydial

import (
	"context"
	"errors"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"net"
)

type OutboundEngine interface {
	Supports(model.Proxy) bool
	Dial(context.Context, model.Proxy, string) (net.Conn, error)
}
type engineKey struct{}

var ErrEngineUnavailable = errors.New("external core is temporarily unavailable")

func WithEngine(ctx context.Context, engine OutboundEngine) context.Context {
	return context.WithValue(ctx, engineKey{}, engine)
}
func UsesEngine(ctx context.Context, p model.Proxy) bool {
	engine, _ := ctx.Value(engineKey{}).(OutboundEngine)
	return engine != nil && !Forwardable(p) && engine.Supports(p)
}
func SupportedBy(engine OutboundEngine, p model.Proxy) bool {
	return engine != nil && engine.Supports(p)
}
