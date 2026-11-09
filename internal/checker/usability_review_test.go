package checker

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestOrdinaryProbeRejectsRedirects(t *testing.T) {
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect} {
		assert.Error(t, probeStatusError(&http.Response{StatusCode: code}))
	}
	assert.NoError(t, probeStatusError(&http.Response{StatusCode: http.StatusOK}))
}

func TestCheckUpdatesRegionAndDropsObsoleteQuality(t *testing.T) {
	probe := probeFunc(func(context.Context, model.Proxy, string, time.Duration) (Result, error) {
		return Result{StatusCode: http.StatusNoContent, EgressIP: "203.0.113.1"}, nil
	})
	c := New(1, 1, "http://target", 1024, WithDialer(&stubDialer{}), WithProber(probe), WithGeoResolver(&stubGeo{}))
	p := mkProxy("node", 80, model.SchemeHTTP)
	p.Country, p.Region, p.EgressIP = "JP", geo.RegionOf("JP"), "198.51.100.1"
	p.IPQualityScore, p.IPQualityType, p.ASN, p.ASOrg = 95, "residential", 123, "previous ISP"
	out := c.Check(context.Background(), []model.Proxy{p})
	require.Len(t, out, 1)
	assert.Equal(t, "US", out[0].Country)
	assert.Equal(t, geo.RegionOf("US"), out[0].Region)
	assert.Zero(t, out[0].IPQualityScore)
	assert.Empty(t, out[0].IPQualityType)
	assert.Zero(t, out[0].ASN)
	assert.Empty(t, out[0].ASOrg)
}

func TestProgressFlushesHealthyNodeBeforeSlowBatchFinishes(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	probe := probeFunc(func(ctx context.Context, p model.Proxy, _ string, _ time.Duration) (Result, error) {
		if p.Host == "slow" {
			select {
			case <-release:
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		}
		return Result{StatusCode: http.StatusNoContent}, nil
	})
	c := New(2, 10, "http://target", 1024, WithDialer(&stubDialer{}), WithProber(probe))
	progress := make(chan []model.Proxy, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.CheckWithProgress(context.Background(), []model.Proxy{mkProxy("fast", 80, model.SchemeHTTP), mkProxy("slow", 80, model.SchemeHTTP)}, func(ps []model.Proxy) error {
			progress <- append([]model.Proxy(nil), ps...)
			return nil
		}, 50)
	}()
	select {
	case ps := <-progress:
		require.Len(t, ps, 1)
		assert.Equal(t, "fast", ps[0].Host)
		assert.True(t, ps[0].Alive)
	case <-time.After(2 * time.Second):
		t.Fatal("healthy result was held behind an unfinished batch")
	}
	once.Do(func() { close(release) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("checker did not finish after the slow node completed")
	}
}

func TestProbeHeaderEgressIPIsValidated(t *testing.T) {
	assert.Empty(t, egressIPFromResponse(&http.Response{Header: http.Header{"X-Forwarded-For": {"unknown"}}}))
	assert.Equal(t, "203.0.113.1", egressIPFromResponse(&http.Response{Header: http.Header{"X-Real-Ip": {" 203.0.113.1 "}}}))
}

type hostResolverFunc func(context.Context, string) (string, error)

func (f hostResolverFunc) LookupIP(ctx context.Context, host string) (string, error) {
	return f(ctx, host)
}

func TestDisabledGeoDoesNotResolveHost(t *testing.T) {
	called := false
	c := New(1, 1, "http://target", 1024,
		WithHostResolver(hostResolverFunc(func(context.Context, string) (string, error) {
			called = true
			return "203.0.113.1", nil
		})))
	p := mkProxy("unresolvable.example", 80, model.SchemeHTTP)
	c.attributeCountry(context.Background(), &p, "")
	assert.False(t, called)
}
