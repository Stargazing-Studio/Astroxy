package source

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// GeoNode fetches the free geonode proxy JSON API and extracts the listed
// proxies. The API returns a JSON object with a "data" array of proxy entries
// each containing ip, port and a "type" array of supported protocols.
type GeoNode struct {
	Name_   string
	URL     string
	Fetcher Fetcher
}

// Name returns the configured source name.
func (s *GeoNode) Name() string { return s.Name_ }

// Fetch downloads the geonode JSON and converts it to raw proxies.
func (s *GeoNode) Fetch(ctx context.Context) ([]model.RawProxy, error) {
	if s.Fetcher == nil {
		return nil, fmt.Errorf("no fetcher configured")
	}
	body, err := s.Fetcher.Fetch(ctx, s.URL)
	if err != nil {
		return nil, err
	}
	return ParseGeoNode(body)
}

// geonodeResponse models the subset of the geonode API we need.
type geonodeResponse struct {
	Data []struct {
		IP   string   `json:"ip"`
		Port int      `json:"port"`
		Type []string `json:"type"`
	} `json:"data"`
}

// ParseGeoNode is the pure parser shared with tests.
func ParseGeoNode(body []byte) ([]model.RawProxy, error) {
	var resp geonodeResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("geonode: %w", err)
	}
	var out []model.RawProxy
	for _, e := range resp.Data {
		if e.IP == "" || e.Port <= 0 {
			continue
		}
		scheme := model.SchemeHTTP
		if len(e.Type) > 0 {
			if s := geoTypeToScheme(e.Type[0]); s != "" {
				scheme = s
			}
		}
		out = append(out, model.RawProxy{
			Host:   e.IP,
			Port:   e.Port,
			Scheme: scheme,
			Raw:    e.IP,
		})
	}
	return out, nil
}

// geoTypeToScheme maps geonode's protocol strings to our scheme constants.
func geoTypeToScheme(t string) string {
	switch t {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks4, model.SchemeSocks5, model.SchemeSS, model.SchemeVMess, model.SchemeTrojan:
		return t
	default:
		return ""
	}
}
