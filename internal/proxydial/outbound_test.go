package proxydial

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestEveryProtocolHonorsEndpointPolicy(t *testing.T) {
	policy, err := netguard.New(nil)
	require.NoError(t, err)
	ctx := netguard.WithPolicy(context.Background(), policy)
	for _, scheme := range []string{model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks5, model.SchemeSocks4, model.SchemeSS, model.SchemeVMess, model.SchemeVLESS, model.SchemeTrojan, model.SchemeHysteria2, model.SchemeAnyTLS, model.SchemeTUIC} {
		t.Run(scheme, func(t *testing.T) {
			p := model.Proxy{Host: "127.0.0.1", Port: 1, Scheme: scheme, Password: "b831f8a4-3a28-4e87-bf4d-7a3f8c1e9d12", Username: "fixture"}
			conn, err := DialContext(ctx, p, "example.com:443")
			if conn != nil {
				conn.Close()
			}
			require.ErrorIs(t, err, netguard.ErrDenied)
		})
	}
}

func TestTLSBypassRequiresExplicitPermission(t *testing.T) {
	ctx := WithTLSVerification(context.Background(), true)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("untrusted TLS must fail before HTTP") }))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	policy, _ := netguard.New([]string{"127.0.0.1/32"})
	ctx = netguard.WithPolicy(ctx, policy)
	p := model.Proxy{Host: host, Port: n, Scheme: model.SchemeHTTPS, Transport: &model.Transport{SkipCert: true}}
	_, err := DialContext(ctx, p, "example.com:443")
	var certError *tls.CertificateVerificationError
	require.ErrorAs(t, err, &certError)
	require.True(t, p.Transport.SkipCert)
}

func TestVerifiedProxyPreservesOriginalIdentityAndRelays(t *testing.T) {
	tr := &model.Transport{TLS: true, SkipCert: true, SNI: "proxy.example"}
	p := model.Proxy{Host: "proxy.example", Transport: tr, Relays: []model.RelayHop{{Transport: tr}}}
	hash := model.ConfigHashOf(p)
	verified := VerifiedProxy(p)
	require.False(t, verified.Transport.SkipCert)
	require.False(t, verified.Relays[0].Transport.SkipCert)
	require.True(t, p.Transport.SkipCert)
	require.True(t, p.Relays[0].Transport.SkipCert)
	require.Equal(t, hash, model.ConfigHashOf(p))
	require.Equal(t, "proxy.example", verified.Transport.SNI)
}
