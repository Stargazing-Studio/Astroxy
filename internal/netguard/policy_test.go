package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPublicPolicy(t *testing.T) {
	p, err := New(nil)
	require.NoError(t, err)
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "198.18.0.17", "::1", "fe80::1%eth0", "fc00::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::"} {
		t.Run(raw, func(t *testing.T) { require.ErrorIs(t, p.Check(netip.MustParseAddr(raw)), ErrDenied) })
	}
	for _, raw := range []string{"1.1.1.1", "2606:4700:4700::1111", "64:ff9b::101:101"} {
		require.NoError(t, p.Check(netip.MustParseAddr(raw)))
	}
}

func TestScopedPermission(t *testing.T) {
	p, err := New([]string{"10.2.0.0/16", "127.0.0.1/32"})
	require.NoError(t, err)
	require.NoError(t, p.Check(netip.MustParseAddr("10.2.5.1")))
	require.NoError(t, p.Check(netip.MustParseAddr("127.0.0.1")))
	require.ErrorIs(t, p.Check(netip.MustParseAddr("10.3.0.1")), ErrDenied)
	_, err = New([]string{"invalid"})
	require.Error(t, err)
}

func TestResolvedAddressIsPinned(t *testing.T) {
	p, _ := New(nil)
	lookups := 0
	p.lookup = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		if lookups > 1 {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	want := errors.New("fixture dial")
	_, err := p.Dial(context.Background(), "tcp", "rebind.example:443", func(_ context.Context, network, address string) (net.Conn, error) {
		require.Equal(t, "1.1.1.1:443", address)
		return nil, want
	})
	require.ErrorIs(t, err, want)
	require.Equal(t, 1, lookups)
}

func TestMixedDNSNeverDials(t *testing.T) {
	p, _ := New(nil)
	p.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("::ffff:10.0.0.1")}, nil
	}
	_, err := p.Dial(context.Background(), "tcp", "mixed.example:80", func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("unsafe DNS must not reach dialer")
		return nil, nil
	})
	require.ErrorIs(t, err, ErrDenied)
	_, err = p.UDPAddr(context.Background(), "mixed.example", 443)
	require.ErrorIs(t, err, ErrDenied)
}

func TestUDPDestinationPolicy(t *testing.T) {
	p, _ := New(nil)
	_, err := p.UDPAddr(context.Background(), "127.0.0.1", 443)
	require.ErrorIs(t, err, ErrDenied)
	p, _ = New([]string{"127.0.0.1/32"})
	addr, err := p.UDPAddr(context.Background(), "127.0.0.1", 443)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:443", addr.String())
}

func TestIPv6BlackholeDoesNotStarveIPv4(t *testing.T) {
	p, _ := New(nil)
	p.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("2606:4700:4700::1111"), netip.MustParseAddr("1.1.1.1")}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	v4, peer := net.Pipe()
	defer peer.Close()
	v6Stopped := make(chan struct{})
	conn, err := p.Dial(ctx, "tcp", "dual.example:443", func(ctx context.Context, _, address string) (net.Conn, error) {
		if address == "1.1.1.1:443" {
			return v4, nil
		}
		<-ctx.Done()
		close(v6Stopped)
		return nil, ctx.Err()
	})
	require.NoError(t, err)
	conn.Close()
	select {
	case <-v6Stopped:
	case <-ctx.Done():
		t.Fatal("unused address dial was not cancelled")
	}
}
