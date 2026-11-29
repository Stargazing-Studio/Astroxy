package netguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var ErrDNSUnavailable = errors.New("configured proxy DNS is unavailable; check the resolver address or network and retry")

func ValidateDNS(endpoint string) error {
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Path == "" {
		return errors.New("proxy DNS must be an HTTPS DNS-over-HTTPS URL without credentials, query or fragment")
	}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		return errors.New("proxy DNS URL must use an IP address to avoid system DNS and Fake-IP")
	}
	if port := u.Port(); port != "" {
		if n, err := net.LookupPort("tcp", port); err != nil || n < 1 {
			return errors.New("invalid proxy DNS port")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return errors.New("invalid proxy DNS port")
	}
	return nil
}

func NewWithDNS(cidrs []string, endpoint string) (*Policy, error) {
	p, err := New(cidrs)
	if err != nil {
		return nil, err
	}
	if err := ValidateDNS(endpoint); err != nil {
		return nil, err
	}
	if endpoint == "" {
		return p, nil
	}
	u, _ := url.Parse(endpoint)
	ip, _ := netip.ParseAddr(u.Hostname())
	if err := p.Check(ip); err != nil {
		return nil, fmt.Errorf("proxy DNS endpoint: %w", err)
	}
	client := &http.Client{Transport: p.Transport(), Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r := &dohResolver{endpoint: endpoint, client: client, cache: map[string]dnsEntry{}}
	p.lookup = r.lookup
	p.closeIdle = client.CloseIdleConnections
	return p, nil
}

func (p *Policy) CloseIdleConnections() {
	if p != nil && p.closeIdle != nil {
		p.closeIdle()
	}
}

type dnsEntry struct {
	ips     []netip.Addr
	expires time.Time
}
type dohResolver struct {
	endpoint string
	client   *http.Client
	mu       sync.Mutex
	cache    map[string]dnsEntry
}

func (r *dohResolver) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	key := strings.ToLower(strings.TrimSuffix(host, "."))
	r.mu.Lock()
	cached, ok := r.cache[key]
	r.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return append([]netip.Addr(nil), cached.ips...), nil
	}
	name, err := dnsmessage.NewName(key + ".")
	if err != nil {
		return nil, err
	}
	type answer struct {
		ips []netip.Addr
		ttl time.Duration
		err error
	}
	results := make(chan answer, 2)
	for _, qtype := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		go func() { ips, ttl, err := r.query(ctx, name, qtype); results <- answer{ips, ttl, err} }()
	}
	ips := []netip.Addr{}
	ttl := time.Minute
	var failures []error
	for range 2 {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("%w: %w", ErrDNSUnavailable, ctx.Err())
			}
			return nil, ctx.Err()
		case result := <-results:
			if result.err != nil {
				failures = append(failures, result.err)
				continue
			}
			ips = append(ips, result.ips...)
			ttl = min(ttl, result.ttl)
		}
	}
	if len(ips) == 0 {
		if len(failures) > 0 {
			for _, failure := range failures {
				var dnsError *net.DNSError
				if !errors.As(failure, &dnsError) || !dnsError.IsNotFound {
					return nil, fmt.Errorf("%w: %w", ErrDNSUnavailable, errors.Join(failures...))
				}
			}
			return nil, errors.Join(failures...)
		}
		return nil, &net.DNSError{Name: host, Err: "no addresses returned by proxy DNS", IsNotFound: true}
	}
	// Keep IPv4 first, matching the external core's single-address mapping.
	ordered := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if ip.Is4() {
			ordered = append(ordered, ip)
		}
	}
	for _, ip := range ips {
		if !ip.Is4() {
			ordered = append(ordered, ip)
		}
	}
	if ttl > 0 {
		r.mu.Lock()
		if len(r.cache) >= 1024 {
			for k := range r.cache {
				delete(r.cache, k)
				break
			}
		}
		r.cache[key] = dnsEntry{append([]netip.Addr(nil), ordered...), time.Now().Add(ttl)}
		r.mu.Unlock()
	}
	return ordered, nil
}

func (r *dohResolver) query(ctx context.Context, name dnsmessage.Name, qtype dnsmessage.Type) ([]netip.Addr, time.Duration, error) {
	question := dnsmessage.Question{Name: name, Type: qtype, Class: dnsmessage.ClassINET}
	query := dnsmessage.Message{Header: dnsmessage.Header{RecursionDesired: true}, Questions: []dnsmessage.Question{question}}
	body, err := query.Pack()
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("proxy DNS returned HTTP %d", resp.StatusCode)
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if media != "application/dns-message" {
		return nil, 0, errors.New("proxy DNS returned an unexpected content type")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil {
		return nil, 0, err
	}
	if len(raw) > 65535 {
		return nil, 0, errors.New("proxy DNS response too large")
	}
	var message dnsmessage.Message
	if err := message.Unpack(raw); err != nil {
		return nil, 0, err
	}
	if !message.Response || message.Truncated || message.ID != query.ID || len(message.Questions) != 1 || message.Questions[0] != question {
		return nil, 0, errors.New("proxy DNS response does not match the question")
	}
	if message.RCode != dnsmessage.RCodeSuccess {
		return nil, 0, &net.DNSError{Name: name.String(), Err: message.RCode.String(), IsNotFound: message.RCode == dnsmessage.RCodeNameError}
	}
	allowed := map[string]bool{strings.ToLower(name.String()): true}
	for i := 0; i < len(message.Answers); i++ {
		for _, a := range message.Answers {
			if c, ok := a.Body.(*dnsmessage.CNAMEResource); ok && allowed[strings.ToLower(a.Header.Name.String())] {
				allowed[strings.ToLower(c.CNAME.String())] = true
			}
		}
	}
	ips := []netip.Addr{}
	ttl := time.Minute
	for _, a := range message.Answers {
		if !allowed[strings.ToLower(a.Header.Name.String())] || a.Header.Class != dnsmessage.ClassINET {
			continue
		}
		ttl = min(ttl, time.Duration(a.Header.TTL)*time.Second)
		switch v := a.Body.(type) {
		case *dnsmessage.AResource:
			if qtype == dnsmessage.TypeA {
				ips = append(ips, netip.AddrFrom4(v.A))
			}
		case *dnsmessage.AAAAResource:
			if qtype == dnsmessage.TypeAAAA {
				ips = append(ips, netip.AddrFrom16(v.AAAA))
			}
		}
	}
	return ips, ttl, nil
}
