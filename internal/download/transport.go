package download

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

type routeKey struct{}
type route struct{ proxy *url.URL }

type Transport struct {
	base        *http.Transport
	policy      *netguard.Policy
	selectProxy proxySelector
}

func New(policy *netguard.Policy, setting string) (*Transport, error) {
	selector, err := selectProxy(setting)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		policy = &netguard.Policy{}
	}
	t := &Transport{base: policy.Transport(), policy: policy, selectProxy: selector}
	t.base.Proxy = func(r *http.Request) (*url.URL, error) {
		selected, _ := r.Context().Value(routeKey{}).(route)
		return selected.proxy, nil
	}
	t.base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		selected, _ := ctx.Value(routeKey{}).(route)
		if selected.proxy != nil {
			// Only the trusted upstream is dialed here; the target goes through its handshake.
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, address)
		}
		return policy.DialContext(ctx, network, address)
	}
	return t, nil
}

func (t *Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	proxy, err := t.selectProxy(r)
	if err == nil && proxy != nil {
		err = t.checkProxiedTarget(r.URL)
	}
	if err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	return t.base.RoundTrip(r.Clone(context.WithValue(r.Context(), routeKey{}, route{proxy: proxy})))
}

var numericHost = regexp.MustCompile(`(?i)^(0x[0-9a-f]+|[0-9]+)(\.(0x[0-9a-f]+|[0-9]+))*$`)

func (t *Transport) checkProxiedTarget(u *url.URL) error {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return t.policy.Check(ip)
	}
	if !strings.Contains(host, ".") || strings.ContainsAny(host, ":%") || numericHost.MatchString(host) ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("%w: local or ambiguous download hostname", netguard.ErrDenied)
	}
	// DNS for domain targets belongs to the trusted upstream, including Clash Fake-IP mapping.
	return nil
}

func (t *Transport) CloseIdleConnections() { t.base.CloseIdleConnections() }
