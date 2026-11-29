package source

import (
	"context"
	"os"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/stretchr/testify/require"
)

type catalogFixture string

func (f catalogFixture) Fetch(context.Context, string) ([]byte, error) { return []byte(f), nil }

func TestCatalogMatchesBootstrapAndParsesFormats(t *testing.T) {
	for _, path := range []string{"../config/templates/config.yaml", "../config/templates/config.docker.yaml"} {
		cfg, err := config.Load(path)
		require.NoError(t, err)
		for _, item := range config.SourceCatalog() {
			t.Run(path+"/"+item.Name, func(t *testing.T) {
				var found *config.SourceConfig
				for i := range cfg.Sources {
					if cfg.Sources[i].Name == item.Name {
						found = &cfg.Sources[i]
						break
					}
				}
				require.NotNil(t, found)
				require.Equal(t, item.URL, found.URL)
				require.Equal(t, item.Scheme, found.Scheme)
				require.Equal(t, item.ExtractRegex, found.ExtractRegex)
				require.Equal(t, !item.Large, found.Enabled)
				require.Equal(t, "1h", found.RefreshInterval)
				body := "198.51.100.10:1080\n"
				if item.ExtractRegex != "" {
					body = "198.51.100.10:1080:United States\n"
				}
				if item.Large {
					body = item.Scheme + "://198.51.100.10:1080\n"
				}
				src, err := build(*found, catalogFixture(body), "")
				require.NoError(t, err)
				nodes, err := src.Fetch(context.Background())
				require.NoError(t, err)
				require.Len(t, nodes, 1)
				require.Equal(t, item.Scheme, nodes[0].Scheme)
				require.Equal(t, "198.51.100.10", nodes[0].Host)
			})
		}
	}
}

func TestCatalogCapturedFeeds(t *testing.T) {
	dir := os.Getenv("ASTROXY_SOURCE_SAMPLES")
	if dir == "" {
		t.Skip("set ASTROXY_SOURCE_SAMPLES to check captured public feeds")
	}
	for _, item := range config.SourceCatalog() {
		t.Run(item.Name, func(t *testing.T) {
			body, err := os.ReadFile(dir + "/" + item.Name + ".txt")
			require.NoError(t, err)
			src, err := build(config.SourceConfig{Name: item.Name, Type: "listparser", Scheme: item.Scheme, ExtractRegex: item.ExtractRegex}, catalogFixture(body), "")
			require.NoError(t, err)
			nodes, err := src.Fetch(context.Background())
			require.NoError(t, err)
			require.NotEmpty(t, nodes)
			for _, node := range nodes {
				require.Equal(t, item.Scheme, node.Scheme)
			}
		})
	}
}
