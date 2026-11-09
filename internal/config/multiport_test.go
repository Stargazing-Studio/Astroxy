package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMultiPortRangeValidation(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		start, end, http, socks int
		enabled, valid          bool
	}{
		{"single", 10000, 10000, 0, 0, true, true},
		{"bounds", 1, 65535, 0, 0, true, true},
		{"zero", 0, 10000, 0, 0, true, false},
		{"negative", -1, 10000, 0, 0, true, false},
		{"too high", 10000, 65536, 0, 0, true, false},
		{"inverted", 10001, 10000, 0, 0, true, false},
		{"http overlap", 10000, 10002, 10001, 0, true, false},
		{"socks overlap", 10000, 10002, 0, 10002, true, false},
		{"same dedicated ports", 0, 0, 8080, 8080, false, false},
		{"disabled unused range", 0, 0, 0, 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{}
			cfg.ApplyDefaults()
			cfg.Entry = EntryConfig{EnableMultiPort: tc.enabled, PortRangeStart: tc.start, PortRangeEnd: tc.end, HTTPPort: tc.http, SOCKSPort: tc.socks}
			err := cfg.Validate()
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
