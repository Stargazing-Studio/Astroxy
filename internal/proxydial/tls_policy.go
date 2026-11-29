package proxydial

import (
	"context"
	"errors"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

var ErrInsecureTLS = errors.New("proxy disables certificate verification; allow insecure proxy TLS explicitly or fix the node certificate settings")

type verifyTLSKey struct{}

func WithTLSVerification(ctx context.Context, required bool) context.Context {
	return context.WithValue(ctx, verifyTLSKey{}, required)
}

// Connection-only copy; stored settings and node identity stay unchanged.
func VerifiedProxy(p model.Proxy) model.Proxy {
	verified := func(t *model.Transport) *model.Transport {
		if t == nil || !t.SkipCert {
			return t
		}
		copy := *t
		copy.SkipCert = false
		return &copy
	}
	p.Transport = verified(p.Transport)
	if len(p.Relays) > 0 {
		p.Relays = append([]model.RelayHop(nil), p.Relays...)
		for i := range p.Relays {
			p.Relays[i].Transport = verified(p.Relays[i].Transport)
		}
	}
	return p
}
