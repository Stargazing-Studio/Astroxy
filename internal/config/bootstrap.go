package config

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed templates/config.yaml
var defaultConfig []byte

// LoadOrCreate bootstraps a missing config; existing files retain Load's validation.
func LoadOrCreate(path string) (*Config, bool, error) {
	cfg, err := Load(path)
	if !errors.Is(err, os.ErrNotExist) {
		return cfg, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, fmt.Errorf("create config directory: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".astroxy-config-*")
	if err != nil {
		return nil, false, fmt.Errorf("create config: %w", err)
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(defaultConfig)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return nil, false, fmt.Errorf("write config: %w", err)
	}
	// Publish a complete file without replacing a concurrently created config.
	err = os.Link(f.Name(), path)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, false, fmt.Errorf("create config %s: %w", path, err)
	}
	created := err == nil
	cfg, err = Load(path)
	return cfg, created, err
}
