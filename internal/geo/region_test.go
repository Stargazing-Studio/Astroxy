package geo

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRegionOf covers the country -> region mapping for every region plus the
// unknown fallback and case-insensitivity.
func TestRegionOf(t *testing.T) {
	cases := []struct {
		code string
		want string
	}{
		{"US", RegionNorthAmerica},
		{"CA", RegionNorthAmerica},
		{"MX", RegionNorthAmerica},
		{"GB", RegionEurope},
		{"DE", RegionEurope},
		{"FR", RegionEurope},
		{"RU", RegionEurope},
		{"JP", RegionAsiaPacific},
		{"CN", RegionAsiaPacific},
		{"SG", RegionAsiaPacific},
		{"AU", RegionOceania},
		{"NZ", RegionOceania},
		{"BR", RegionOther}, // South America falls into Other per contract
		{"", RegionOther},
		{"xx", RegionOther}, // unknown lowercase handled below
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			assert.Equal(t, tc.want, RegionOf(tc.code))
		})
	}
}

// TestRegionOfCaseInsensitive verifies the lookup ignores case/whitespace.
func TestRegionOfCaseInsensitive(t *testing.T) {
	assert.Equal(t, RegionNorthAmerica, RegionOf(" us "))
	assert.Equal(t, RegionEurope, RegionOf("de"))
}

// TestRegionsList verifies the contract-ordered list.
func TestRegionsList(t *testing.T) {
	assert.Equal(t,
		[]string{RegionAsiaPacific, RegionEurope, RegionNorthAmerica, RegionOceania, RegionOther},
		Regions)
}
