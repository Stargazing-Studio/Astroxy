package entry

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/stretchr/testify/require"
)

func TestDynamicRouteParsing(t *testing.T) {
	r, err := parseDynamicRoute("astroxy;cc=us;type=residential;session=task01;ttl=300", true)
	require.NoError(t, err)
	require.Equal(t, "US", r.Country)
	require.Equal(t, 300, r.TTL)
	r, err = parseDynamicRoute("ordinary-user", false)
	require.NoError(t, err)
	require.False(t, r.Active)
	for _, username := range []string{"astroxy;", "astroxy;cc=USA", "astroxy;cc=US;cc=JP", "astroxy;type=res", "astroxy;ttl=600", "astroxy;session=bad/id", "astroxy;session=a;ttl=0", "astroxy;session=a;ttl=86401", "astroxy;session=a;ttl=1m", "astroxy;unknown=x", "astroxy;session=" + strings.Repeat("a", 65), "astroxy;cc=US;"} {
		_, err := parseDynamicRoute(username, true)
		require.Error(t, err, username)
	}
	_, err = parseDynamicRoute("astroxy;cc=US", false)
	require.Error(t, err)
}

func TestDynamicRouteHTTPAndSOCKSRestrictions(t *testing.T) {
	port := freePortRange(t, 2)
	p := testProfile("regional", port, "US")
	p.DynamicRouting = true
	p.MaxDynamicSessions = 10
	p.Rules = []config.RuleConfig{{Match: "direct.example", Action: "direct"}, {Match: "pinned.example", Action: "proxy", Target: "jp"}}
	nodes := []model.Proxy{{ID: "us-res", Country: "US", IPQualityType: "residential", EgressIP: "1.1.1.1"}, {ID: "us-dc", Country: "US", IPQualityType: "datacenter", EgressIP: "8.8.8.8"}, {ID: "jp", Country: "JP", IPQualityType: "residential"}}
	svc := New(Config{Profiles: []config.ListenerProfile{p}, AllowPrivateTargets: true}, &stubSource{nodes: nodes, byID: map[string]model.Proxy{"jp": nodes[2]}}, WithForwarder(multiPortEcho{}))
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()
	for _, scheme := range []string{model.SchemeHTTP, model.SchemeSocks5} {
		for _, tc := range []struct{ username, target, want string }{
			{"astroxy;cc=US;type=residential;session=one;ttl=300", "example.com:443", "us-res"},
			{"astroxy;cc=US;type=datacenter", "example.com:443", "us-dc"},
			{"astroxy;cc=US;type=residential", "pinned.example:443", "us-res"},
			{"astroxy;cc=JP", "example.com:443", ""},
			{"astroxy;cc=US", "direct.example:443", ""},
			{"astroxy;ttl=300", "example.com:443", ""},
		} {
			t.Run(scheme+"/"+tc.username+"/"+tc.target, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				proxy := model.Proxy{Scheme: scheme, Host: "127.0.0.1", Port: port, Username: tc.username, Password: "regional-secret"}
				conn, err := proxydial.DialContext(ctx, proxy, tc.target)
				if conn != nil {
					defer conn.Close()
				}
				if tc.want == "" {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				conn.SetDeadline(time.Now().Add(time.Second))
				line, err := bufio.NewReader(conn).ReadString('\n')
				require.NoError(t, err)
				require.Equal(t, tc.want+"\n", line)
			})
		}
	}
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	require.NoError(t, err)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	_, err = fmt.Fprintf(conn, "CONNECT 8.8.8.8:443 HTTP/1.1\r\nProxy-Authorization: Basic %s\r\n\r\n", base64.StdEncoding.EncodeToString([]byte("astroxy;bad=route:wrong")))
	require.NoError(t, err)
	line, err := bufio.NewReader(conn).ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "407", "authenticate before interpreting route parameters")
}

func TestDynamicSessionQuotaIsolationAndExpiry(t *testing.T) {
	nodes := []model.Proxy{{ID: "a", Country: "US", EgressIP: "1.1.1.1"}}
	svc := New(Config{DynamicRouting: true, MaxDynamicSessions: 2}, &stubSource{nodes: nodes})
	r, err := parseDynamicRoute("astroxy;cc=US;session=one;ttl=300", true)
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), routeKey{}, r)
	for _, account := range []string{"client-a", "client-b"} {
		_, ok := svc.selectConnectionNode(ctx, "example.com:443", account)
		require.True(t, ok)
	}
	require.Equal(t, 2, svc.sticky.ActiveCount("\x00route/", time.Now().UnixNano()))
	_, ok := svc.selectConnectionNode(ctx, "example.com:443", "client-c")
	require.False(t, ok)
	_, ok = svc.selectConnectionNode(ctx, "example.com:443", "client-a")
	require.True(t, ok, "existing session must survive a full quota")
	key := r.accountKey("client-a")
	lease, ok := svc.sticky.GetLease(key)
	require.True(t, ok)
	require.InDelta(t, 300*time.Second, lease.ExpiryNs-time.Now().UnixNano(), float64(time.Second))
	lease.ExpiryNs = time.Now().Add(-time.Second).UnixNano()
	svc.sticky.CreateLease(key, lease)
	_, ok = svc.selectConnectionNode(ctx, "example.com:443", "client-c")
	require.True(t, ok)
	_, ok = svc.sticky.GetLease(key)
	require.False(t, ok)
	require.EqualValues(t, 2, svc.LeaseLoadStats().Count("1.1.1.1"))
	r.Country = "JP"
	_, ok = svc.selectRetryNode(context.WithValue(context.Background(), routeKey{}, r), "example.com:443", "client-c", nil, nodes[0])
	require.False(t, ok, "single-node retry cannot bypass route filters")
}

func TestDynamicSessionLimitIsAtomic(t *testing.T) {
	svc := New(Config{DynamicRouting: true, MaxDynamicSessions: 3}, &stubSource{nodes: []model.Proxy{{ID: "a", EgressIP: "1.1.1.1"}}})
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := dynamicRoute{Active: true, Session: fmt.Sprint(i), TTL: 600}
			_, ok := svc.selectConnectionNode(context.WithValue(context.Background(), routeKey{}, r), "example.com:443", "same-client")
			if ok {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 3, accepted.Load())
	require.Equal(t, 3, svc.sticky.ActiveCount("\x00route/", time.Now().UnixNano()))
}

func TestDynamicSessionHTTPReportsQuota(t *testing.T) {
	port := freePortRange(t, 1)
	p := testProfile("one", port, "US")
	p.DynamicRouting = true
	p.MaxDynamicSessions = 1
	svc := New(Config{Profiles: []config.ListenerProfile{p}, AllowPrivateTargets: true}, &stubSource{nodes: []model.Proxy{{ID: "node", Country: "US", EgressIP: "1.1.1.1"}}}, WithForwarder(multiPortEcho{}))
	require.NoError(t, svc.Start(context.Background()))
	defer svc.Stop()
	r := dynamicRoute{Active: true, Session: "existing", TTL: 600}
	_, ok := svc.profiles[0].selectConnectionNode(context.WithValue(context.Background(), routeKey{}, r), "8.8.8.8:443", "client")
	require.True(t, ok)
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	require.NoError(t, err)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	_, err = fmt.Fprintf(conn, "CONNECT 8.8.8.8:443 HTTP/1.1\r\nProxy-Authorization: Basic %s\r\n\r\n", base64.StdEncoding.EncodeToString([]byte("astroxy;session=new:one-secret")))
	require.NoError(t, err)
	line, err := bufio.NewReader(conn).ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "429")
}
