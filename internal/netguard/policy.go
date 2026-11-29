package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

var ErrDenied = errors.New("outbound address is not permitted")

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"), netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff00::/8"),
}

type Policy struct {
	allowed   []netip.Prefix
	lookup    func(context.Context, string) ([]netip.Addr, error)
	closeIdle func()
}

func New(cidrs []string) (*Policy, error) {
	p := &Policy{}
	for _, raw := range cidrs {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("invalid outbound CIDR %q", raw)
		}
		p.allowed = append(p.allowed, prefix.Masked())
	}
	return p, nil
}

func (p *Policy) Check(ip netip.Addr) error {
	if !ip.IsValid() {
		return ErrDenied
	}
	ip = ip.Unmap()
	for _, prefix := range p.allowed {
		if prefix.Contains(ip) {
			return nil
		}
	}
	if ip.Zone() != "" || !ip.IsGlobalUnicast() {
		return fmt.Errorf("%w: %s", ErrDenied, ip)
	}
	// The well-known NAT64 prefix carries the actual IPv4 destination.
	if netip.MustParsePrefix("64:ff9b::/96").Contains(ip) {
		b := ip.As16()
		return p.Check(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	for _, prefix := range reserved {
		if prefix.Contains(ip) {
			return fmt.Errorf("%w: %s", ErrDenied, ip)
		}
	}
	return nil
}

func (p *Policy) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	ips := []netip.Addr{}
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = append(ips, ip)
	} else {
		lookup := p.lookup
		if lookup == nil {
			lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			}
		}
		var err error
		ips, err = lookup(ctx, host)
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, &net.DNSError{Name: host, Err: "no addresses returned", IsNotFound: true}
	}
	for _, ip := range ips {
		if err := p.Check(ip); err != nil {
			return nil, err
		}
	}
	return ips, nil
}

type DialFunc func(context.Context, string, string) (net.Conn, error)

func (p *Policy) Dial(ctx context.Context, network, address string, next DialFunc) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := p.Resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	primary, fallback := []netip.Addr{}, []netip.Addr{}
	for _, ip := range ips {
		if network == "tcp4" && !ip.Unmap().Is4() || network == "tcp6" && !ip.Is6() {
			continue
		}
		if len(primary) == 0 || ip.Unmap().Is4() == primary[0].Unmap().Is4() {
			primary = append(primary, ip)
		} else {
			fallback = append(fallback, ip)
		}
	}
	if len(primary) == 0 {
		return nil, errors.New("no address for requested network")
	}
	dialGroup := func(ctx context.Context, group []netip.Addr) (net.Conn, error) {
		var failures []error
		for i, ip := range group {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			attempt, cancel := context.WithCancel(ctx)
			if deadline, ok := ctx.Deadline(); ok {
				cancel()
				attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(group)-i))
			}
			conn, err := next(attempt, network, net.JoinHostPort(ip.String(), port))
			cancel()
			if err == nil {
				return conn, nil
			}
			failures = append(failures, err)
		}
		return nil, errors.Join(failures...)
	}
	if len(fallback) == 0 {
		return dialGroup(ctx, primary)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		conn net.Conn
		err  error
	}
	results := make(chan result)
	start := func(group []netip.Addr) {
		go func() {
			conn, err := dialGroup(ctx, group)
			select {
			case results <- result{conn, err}:
			case <-ctx.Done():
				if conn != nil {
					_ = conn.Close()
				}
			}
		}()
	}
	start(primary)
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	started, completed := 1, 0
	var failures []error
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			if started == 1 {
				start(fallback)
				started++
			}
		case r := <-results:
			if r.err == nil {
				return r.conn, nil
			}
			failures = append(failures, r.err)
			completed++
			if started == 1 {
				start(fallback)
				started++
			}
			if completed == 2 {
				return nil, errors.Join(failures...)
			}
		}
	}
}

func (p *Policy) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return p.Dial(ctx, network, address, (&net.Dialer{Timeout: 10 * time.Second}).DialContext)
}

func (p *Policy) UDPAddr(ctx context.Context, host string, port int) (*net.UDPAddr, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid UDP port %s", strconv.Itoa(port))
	}
	ips, err := p.Resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ips[0], uint16(port))), nil
}

func (p *Policy) Transport() *http.Transport {
	return &http.Transport{DialContext: p.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 16, MaxIdleConnsPerHost: 2}
}

type policyKey struct{}

// WithPolicy scopes proxy-server permissions to this operation, including nested handshakes.
func WithPolicy(ctx context.Context, p *Policy) context.Context {
	return context.WithValue(ctx, policyKey{}, p)
}

func FromContext(ctx context.Context) *Policy {
	p, _ := ctx.Value(policyKey{}).(*Policy)
	return p
}

// Dial preserves injected low-level dialers; production callers supply a policy.
func Dial(ctx context.Context, network, address string, next DialFunc) (net.Conn, error) {
	if p := FromContext(ctx); p != nil {
		return p.Dial(ctx, network, address, next)
	}
	return next(ctx, network, address)
}
