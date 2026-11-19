package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadOrCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.yaml")
	cfg, created, err := LoadOrCreate(path)
	require.NoError(t, err)
	require.True(t, created)
	require.True(t, cfg.RefreshOnStartup)
	require.NotEmpty(t, cfg.Sources)
	require.Equal(t, "127.0.0.1:8090", cfg.API.Addr)
	require.Equal(t, 8081, cfg.Entry.HTTPPort)
	original := []byte("sources: []\nrefresh_on_startup: false\napi:\n  addr: 127.0.0.1:19000\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))
	cfg, created, err = LoadOrCreate(path)
	require.NoError(t, err)
	require.False(t, created)
	require.False(t, cfg.RefreshOnStartup)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, original, data)
	require.NoError(t, os.WriteFile(path, []byte("invalid: ["), 0o600))
	_, created, err = LoadOrCreate(path)
	require.Error(t, err)
	require.False(t, created)
	_, _, err = LoadOrCreate(filepath.Join(path, "file.yaml"))
	require.Error(t, err)
}

func TestConcurrentConfigBootstrap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, err := LoadOrCreate(path); require.NoError(t, err) }()
	}
	wg.Wait()
	_, err := Load(path)
	require.NoError(t, err)
}
