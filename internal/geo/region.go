package geo

import "strings"

// Region constants returned by RegionOf. They match the v2 API contract's
// byRegion keys (§2 stats and §3 regions list).
const (
	RegionAsiaPacific  = "Asia Pacific"
	RegionEurope       = "Europe"
	RegionNorthAmerica = "North America"
	RegionOceania      = "Oceania"
	RegionOther        = "Other"
)

// Regions is the stable, contract-ordered list returned by /api/nodes/regions
// and used to initialize the byRegion stats map.
var Regions = []string{
	RegionAsiaPacific,
	RegionEurope,
	RegionNorthAmerica,
	RegionOceania,
	RegionOther,
}

func NormalizeRegionPreference(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "Any") {
		return "Any", true
	}
	for _, region := range Regions {
		if strings.EqualFold(value, region) {
			return region, true
		}
	}
	return value, false
}

// countryRegion maps an ISO-3166 alpha-2 code (upper-case) to a region label.
// The table is intentionally compact — it covers the common proxy-source
// countries; unmapped codes fall back to RegionOther (or to the Europe / North
// America code sets checked after the map).
var countryRegion = map[string]string{
	// Asia Pacific
	"CN": RegionAsiaPacific, "HK": RegionAsiaPacific, "TW": RegionAsiaPacific,
	"JP": RegionAsiaPacific, "KR": RegionAsiaPacific, "SG": RegionAsiaPacific,
	"IN": RegionAsiaPacific, "ID": RegionAsiaPacific, "TH": RegionAsiaPacific,
	"VN": RegionAsiaPacific, "MY": RegionAsiaPacific, "PH": RegionAsiaPacific,
	// Oceania
	"AU": RegionOceania, "NZ": RegionOceania, "FJ": RegionOceania, "PG": RegionOceania,
}

// europeCodes is the set of European country codes.
var europeCodes = map[string]struct{}{
	"GB": {}, "FR": {}, "DE": {}, "NL": {}, "BE": {}, "LU": {}, "IE": {},
	"ES": {}, "PT": {}, "IT": {}, "CH": {}, "AT": {}, "SE": {}, "NO": {},
	"DK": {}, "FI": {}, "PL": {}, "CZ": {}, "SK": {}, "HU": {}, "RO": {},
	"BG": {}, "GR": {}, "HR": {}, "SI": {}, "RS": {}, "UA": {}, "BY": {},
	"LT": {}, "LV": {}, "EE": {}, "IS": {}, "AL": {}, "BA": {}, "MK": {},
	"MD": {}, "ME": {}, "RU": {}, "TR": {},
}

// northAmericaCodes is the set of North American country codes.
var northAmericaCodes = map[string]struct{}{
	"US": {}, "CA": {}, "MX": {}, "GT": {}, "BZ": {}, "CR": {}, "SV": {},
	"HN": {}, "NI": {}, "PA": {}, "CU": {}, "DO": {}, "JM": {}, "HT": {},
	"BS": {}, "TT": {}, "BB": {}, "GD": {},
}

// RegionOf maps an ISO-3166 alpha-2 country code to one of the five region
// labels from the v2 contract. Unknown / empty codes return RegionOther. The
// lookup is case-insensitive.
func RegionOf(countryCode string) string {
	code := strings.ToUpper(strings.TrimSpace(countryCode))
	if code == "" {
		return RegionOther
	}
	if r, ok := countryRegion[code]; ok {
		return r
	}
	if _, ok := europeCodes[code]; ok {
		return RegionEurope
	}
	if _, ok := northAmericaCodes[code]; ok {
		return RegionNorthAmerica
	}
	return RegionOther
}
