package source

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

func TestAutoSubscriptionParsesCommonSourceBodies(t *testing.T) {
	cases := map[string]struct{ body, scheme string }{
		"clash":      {"proxies:\n- {name: test, type: http, server: 192.0.2.1, port: 8080}\n", model.SchemeHTTP},
		"base64":     {base64.StdEncoding.EncodeToString([]byte("trojan://secret@192.0.2.1:443#test")), model.SchemeTrojan},
		"raw":        {"192.0.2.1:8080\n", model.SchemeHTTP},
		"http URI":   {"http://user:secret@192.0.2.1:8080#test\n", model.SchemeHTTP},
		"socks IPv6": {"socks5://u:p@[2001:db8::1]:1080#test\n", model.SchemeSocks5},
		"json":       {`{"data":[{"ip":"192.0.2.1","port":"1080","protocols":["socks5"]}]}`, model.SchemeSocks5},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{Sources: ConfigFromStoreSources([]store.Source{{Name: "auto", URL: "https://example.com/sub", Type: "subscription", Format: "auto", Enabled: true}})}
			m, err := NewManager(cfg, &stubFetcher{body: []byte(tc.body)})
			require.NoError(t, err)
			id := store.SourceID("auto", "https://example.com/sub")
			ps, err := m.FetchSource(context.Background(), id)
			require.NoError(t, err)
			require.Len(t, ps, 1)
			assert.Equal(t, id, ps[0].SourceID)
			assert.Equal(t, "auto", ps[0].Source)
			assert.Equal(t, tc.scheme, ps[0].Scheme)
		})
	}
}

func TestGeoNodePreservesProtocolsAndPortEncodings(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		schemes    []string
	}{
		{"string port", `{"data":[{"ip":"192.0.2.1","port":"1080","protocols":["socks5"]}]}`, []string{model.SchemeSocks5}},
		{"numeric port", `{"data":[{"ip":"192.0.2.1","port":1080,"protocols":["socks5"]}]}`, []string{model.SchemeSocks5}},
		{"legacy type", `{"data":[{"ip":"192.0.2.1","port":1080,"type":["socks4"]}]}`, []string{model.SchemeSocks4}},
		{"multiple protocols", `{"data":[{"ip":"192.0.2.1","port":1080,"protocols":["unsupported","SOCKS4","socks5","socks5"]}]}`, []string{model.SchemeSocks4, model.SchemeSocks5}},
		{"unknown protocol", `{"data":[{"ip":"192.0.2.1","port":1080,"protocols":["unsupported"]}]}`, nil},
		{"missing protocol", `{"data":[{"ip":"192.0.2.1","port":1080}]}`, []string{model.SchemeHTTP}},
		{"invalid endpoints", `{"data":[{"ip":"192.0.2.1","port":65536},{"ip":"192.0.2.1","port":0},{"ip":"","port":1080}]}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps, err := ParseGeoNode([]byte(tc.body))
			require.NoError(t, err)
			require.Len(t, ps, len(tc.schemes))
			for i, scheme := range tc.schemes {
				assert.Equal(t, scheme, ps[i].Scheme)
				assert.Equal(t, 1080, ps[i].Port)
			}
		})
	}
}

func TestAutoSubscriptionPreservesPinnedSchemeAndRejectsHTML(t *testing.T) {
	s := &Subscription{Name_: "test", Scheme: model.SchemeSocks5, Fetcher: &stubFetcher{body: []byte("192.0.2.1:1080")}}
	ps, err := s.Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, ps, 1)
	assert.Equal(t, model.SchemeSocks5, ps[0].Scheme)
	s.Fetcher = &stubFetcher{body: []byte("<html>Please log in</html>")}
	_, err = s.Fetch(context.Background())
	require.ErrorContains(t, err, "no supported nodes")
}

func TestExplicitSourceFormatOverridesSeededAdapter(t *testing.T) {
	cfg := ConfigFromStoreSources([]store.Source{{Name: "edited", Type: "listparser", Format: "clash", URL: "https://example.com/sub", Enabled: true}})
	require.Len(t, cfg, 1)
	assert.Equal(t, "clashyaml", cfg[0].Type)
}
