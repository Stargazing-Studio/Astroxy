package api

import (
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/proxypool/proxypool/internal/config"
)

// configDTO mirrors the frontend AppConfig interface. It uses the same yaml
// field names as the on-disk config (the frontend tolerates extra keys), and
// JSON tags are added so GET /api/config returns the fields the UI renders.
type configDTO struct {
	Sources   []config.SourceConfig `json:"sources" yaml:"sources"`
	Checker   checkerDTO            `json:"checker" yaml:"checker"`
	Scheduler schedulerDTO          `json:"scheduler" yaml:"scheduler"`
	Store     storeDTO              `json:"store" yaml:"store"`
	API       apiDTO                `json:"api" yaml:"api"`
	Geo       geoDTO                `json:"geo" yaml:"geo"`
	UserAgent string                `json:"user_agent" yaml:"user_agent"`
}

type checkerDTO struct {
	Concurrency   int    `json:"concurrency" yaml:"concurrency"`
	TimeoutS      int    `json:"timeout_s" yaml:"timeout_s"`
	SpeedtestURL  string `json:"speedtest_url" yaml:"speedtest_url"`
	DownloadBytes int    `json:"download_bytes" yaml:"download_bytes"`
}

type schedulerDTO struct {
	FetchIntervalS int `json:"fetch_interval_s" yaml:"fetch_interval_s"`
	CheckIntervalS int `json:"check_interval_s" yaml:"check_interval_s"`
}

type storeDTO struct {
	Path string `json:"path" yaml:"path"`
}

type apiDTO struct {
	Addr string `json:"addr" yaml:"addr"`
}

type geoDTO struct {
	MMDBPath  string `json:"mmdb_path" yaml:"mmdb_path"`
	OnlineURL string `json:"online_url" yaml:"online_url"`
	TimeoutS  int    `json:"timeout_s" yaml:"timeout_s"`
}

// configToDTO converts the internal Config to its API DTO.
func configToDTO(c *config.Config) configDTO {
	return configDTO{
		Sources:   c.Sources,
		Checker:   checkerDTO(c.Checker),
		Scheduler: schedulerDTO(c.Scheduler),
		Store:     storeDTO(c.Store),
		API:       apiDTO(c.API),
		Geo:       geoDTO(c.Geo),
		UserAgent: c.UserAgent,
	}
}

// yamlMarshal encodes a config as YAML.
func yamlMarshal(c *config.Config) ([]byte, error) {
	return yaml.Marshal(c)
}

// defaultWriteFile writes data to path, creating parent dirs.
func defaultWriteFile(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
