package netguard

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestDoHUsesRealAnswersAndPreservesAddressPolicy(t *testing.T) {
	for _, address := range []string{"8.8.8.8", "198.18.0.2", "127.0.0.1", "169.254.169.254"} {
		t.Run(address, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				require.Equal(t, "application/dns-message", r.Header.Get("Content-Type"))
				var msg dnsmessage.Message
				raw, _ := io.ReadAll(r.Body)
				require.NoError(t, msg.Unpack(raw))
				msg.Response = true
				q := msg.Questions[0]
				if q.Type == dnsmessage.TypeA {
					msg.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: 60}, Body: &dnsmessage.AResource{A: netip.MustParseAddr(address).As4()}}}
				}
				raw, err := msg.Pack()
				require.NoError(t, err)
				w.Header().Set("Content-Type", "application/dns-message")
				w.Write(raw)
			}))
			defer srv.Close()
			dns := &dohResolver{endpoint: srv.URL, client: srv.Client(), cache: map[string]dnsEntry{}}
			policy, _ := New(nil)
			policy.lookup = dns.lookup
			ips, err := policy.Resolve(context.Background(), "proxy.example")
			if address == "8.8.8.8" {
				require.NoError(t, err)
				require.Equal(t, []netip.Addr{netip.MustParseAddr(address)}, ips)
			} else {
				require.ErrorIs(t, err, ErrDenied)
			}
			_, _ = policy.Resolve(context.Background(), "proxy.example")
			require.EqualValues(t, 2, calls.Load(), "bounded TTL cache reuses A/AAAA responses")
			_, err = policy.Resolve(context.Background(), "198.18.0.9")
			require.ErrorIs(t, err, ErrDenied)
			require.EqualValues(t, 2, calls.Load(), "IP literals never go to DNS")
		})
	}
}

func TestDoHRejectsMismatchedAndUntrustedResponses(t *testing.T) {
	for _, kind := range []string{"redirect", "bad_question", "truncated", "oversize", "content_type", "nxdomain", "certificate"} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "redirect" {
					http.Redirect(w, r, "https://127.0.0.1/private", http.StatusFound)
					return
				}
				var msg dnsmessage.Message
				raw, _ := io.ReadAll(r.Body)
				_ = msg.Unpack(raw)
				msg.Response = true
				switch kind {
				case "bad_question":
					msg.Questions[0].Name, _ = dnsmessage.NewName("wrong.example.")
				case "truncated":
					msg.Truncated = true
				case "nxdomain":
					msg.RCode = dnsmessage.RCodeNameError
				}
				raw, _ = msg.Pack()
				if kind == "oversize" {
					raw = make([]byte, 65536)
				}
				w.Header().Set("Content-Type", "application/dns-message")
				if kind == "content_type" {
					w.Header().Set("Content-Type", "text/html")
				}
				w.Write(raw)
			}))
			defer srv.Close()
			client := srv.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			if kind == "certificate" {
				client = &http.Client{Timeout: time.Second}
			}
			dns := &dohResolver{endpoint: srv.URL, client: client, cache: map[string]dnsEntry{}}
			_, err := dns.lookup(context.Background(), "proxy.example")
			require.Error(t, err)
			if kind != "nxdomain" {
				require.ErrorIs(t, err, ErrDNSUnavailable)
			}
			require.Empty(t, dns.cache)
		})
	}
}

func TestDoHConfigAndCancellation(t *testing.T) {
	for _, value := range []string{"http://1.1.1.1/dns-query", "https://dns.example/dns-query", "https://user:pass@1.1.1.1/dns-query", "https://1.1.1.1/dns-query#fragment", "https://1.1.1.1:0/dns-query", "https://1.1.1.1:/dns-query"} {
		require.Error(t, ValidateDNS(value))
	}
	_, err := NewWithDNS(nil, "https://127.0.0.1/dns-query")
	require.ErrorIs(t, err, ErrDenied)
	p, err := NewWithDNS(nil, "https://1.1.1.1/dns-query")
	require.NoError(t, err)
	defer p.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = p.Resolve(ctx, "proxy.example")
	require.ErrorIs(t, err, context.Canceled)
}
