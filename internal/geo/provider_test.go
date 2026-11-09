package geo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnlineCountryFormats(t *testing.T) {
	for _, tc := range []struct{ name, body, country, label string }{
		{"ip-api", `{"status":"success","countryCode":"us","country":"United States"}`, "US", "United States"},
		{"ipinfo", `{"country":"de"}`, "DE", ""},
		{"ip2location", `{"country_code":"jp","country_name":"Japan"}`, "JP", "Japan"},
		{"ipinfo-lite", `{"country_code":"gb","country":"United Kingdom"}`, "GB", "United Kingdom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(tc.body)) }))
			defer srv.Close()
			r := NewHTTPResolver(srv.URL + "/%s")
			code, label, err := r.Country(context.Background(), "203.0.113.10")
			require.NoError(t, err)
			require.Equal(t, tc.country, code)
			require.Equal(t, tc.label, label)
		})
	}
}

func TestInvalidCountryResponsesAreNotCached(t *testing.T) {
	for _, body := range []string{`{}`, `{"bogon":true}`, `{"countryCode":"GOOGLE"}`, `{"country_code":"-"}`, `{"country":"United States"}`, strings.Repeat(" ", 1<<20) + `{"countryCode":"US"}`} {
		t.Run(body[:min(len(body), 35)], func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if calls == 1 {
					_, _ = w.Write([]byte(body))
					return
				}
				_, _ = w.Write([]byte(`{"countryCode":"US","country":"United States"}`))
			}))
			defer srv.Close()
			r := NewHTTPResolver(srv.URL + "/%s")
			_, _, err := r.Country(context.Background(), "203.0.113.10")
			require.Error(t, err)
			code, _, err := r.Country(context.Background(), "203.0.113.10")
			require.NoError(t, err)
			require.Equal(t, "US", code)
			require.Equal(t, 2, calls)
		})
	}
}
