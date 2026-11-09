package source

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// GeoNode fetches proxy endpoints and their advertised protocols.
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
		return nil, ErrNoFetcher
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
		IP        string      `json:"ip"`
		Port      json.Number `json:"port"`
		Protocols []string    `json:"protocols"`
		Type      []string    `json:"type"`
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
		port, err := e.Port.Int64()
		if e.IP == "" || err != nil || port <= 0 || port > 65535 {
			continue
		}
		protocols := e.Protocols
		if len(protocols) == 0 {
			protocols = e.Type
		}
		if len(protocols) == 0 {
			protocols = []string{model.SchemeHTTP}
		}
		seen := make(map[string]bool, len(protocols))
		for _, protocol := range protocols {
			scheme := geoTypeToScheme(protocol)
			if scheme == "" || seen[scheme] {
				continue
			}
			seen[scheme] = true
			out = append(out, model.RawProxy{
				Host:   e.IP,
				Port:   int(port),
				Scheme: scheme,
				Raw:    e.IP,
			})
		}
	}
	return out, nil
}

// geoTypeToScheme maps geonode's protocol strings to our scheme constants.
func geoTypeToScheme(t string) string {
	switch t = strings.ToLower(strings.TrimSpace(t)); t {
	case model.SchemeHTTP, model.SchemeHTTPS, model.SchemeSocks4, model.SchemeSocks5, model.SchemeSS, model.SchemeVMess, model.SchemeTrojan:
		return t
	default:
		return ""
	}
}
