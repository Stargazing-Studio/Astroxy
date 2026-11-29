// Package proxydial shares proxy handshakes between health checks and entry forwarding.
package proxydial

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// Dialer dials a target through a proxy node, returning a net.Conn that is
// already handshaken with the node and addressed to target (host:port). Bytes
// written to / read from the conn flow through the node to / from the target.
type Dialer interface {
	// Dial returns a tunnel to target established through p. The caller owns
	// the conn and must close it.
	Dial(ctx context.Context, p model.Proxy, target string) (net.Conn, error)
}

// ErrUnsupported marks a scheme or transport the local dialer cannot implement.
var ErrUnsupported = errors.New("proxydial: scheme/transport not supported")

// New selects a protocol dialer and validates its transport. HTTP/HTTPS/SOCKS5 use DialContext.
func New(p model.Proxy) (Dialer, error) {
	if err := transportSupported(p); err != nil {
		return nil, err
	}
	switch p.Scheme {
	case model.SchemeSS:
		return &ssDialer{}, nil
	case model.SchemeVMess:
		return &vmessDialer{}, nil
	case model.SchemeVLESS:
		return &vlessDialer{}, nil
	case model.SchemeTrojan:
		return &trojanDialer{}, nil
	case model.SchemeSocks4:
		return &socks4Dialer{}, nil
	case model.SchemeHysteria2:
		return &hysteria2Dialer{}, nil
	case model.SchemeAnyTLS:
		return &anyTLSDialer{}, nil
	case model.SchemeTUIC:
		return &tuicDialer{}, nil
	default:
		return nil, ErrUnsupported
	}
}

// Forwardable is the entry listener capability; Exportable describes external clients.
func Forwardable(p model.Proxy) bool {
	if len(p.Relays) > 0 {
		return false
	}
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5, model.SchemeSocks4:
		return true
	case model.SchemeSS, model.SchemeVMess, model.SchemeTrojan:
		_, err := New(p)
		return err == nil
	default:
		return false
	}
}

// Exportable includes schemes supported by the default Clash subscription format.
func Exportable(p model.Proxy) bool {
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5,
		model.SchemeSS, model.SchemeVMess, model.SchemeVLESS, model.SchemeTrojan,
		model.SchemeHysteria2, model.SchemeAnyTLS, model.SchemeTUIC:
		return true
	default:
		return false
	}
}

func transportSupported(p model.Proxy) error {
	if len(p.Relays) > 0 {
		return fmt.Errorf("%w: relay requires external engine", ErrUnsupported)
	}
	if p.Transport == nil {
		return nil
	}
	t := p.Transport
	if t.Encryption != "" && t.Encryption != "none" {
		return fmt.Errorf("%w: VLESS encryption requires external engine", ErrUnsupported)
	}
	switch p.Scheme {
	case model.SchemeVMess, model.SchemeVLESS, model.SchemeTrojan:
		if t.Network != "" && t.Network != "tcp" {
			return fmt.Errorf("%w: %s/%s", ErrUnsupported, p.Scheme, t.Network)
		}
	case model.SchemeSS:
		if t.Plugin != "" {
			return fmt.Errorf("%w: Shadowsocks plugin %s", ErrUnsupported, t.Plugin)
		}
	}
	if p.Scheme == model.SchemeVLESS && t.Flow != "" {
		return fmt.Errorf("%w: VLESS flow %s", ErrUnsupported, t.Flow)
	}
	return nil
}

func Probeable(p model.Proxy) bool {
	if len(p.Relays) > 0 {
		return false
	}
	switch p.Scheme {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5:
		return true
	default:
		_, err := New(p)
		return err == nil
	}
}
