package importer

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// TestParseRaw verifies a raw host:port list parses with the right format.
func TestParseRaw(t *testing.T) {
	res := Parse("1.2.3.4:8080\n5.6.7.8:3128 http\n", FormatRaw)
	assert.Equal(t, FormatRaw, res.DetectedFormat)
	assert.Len(t, res.Valid, 2)
	assert.Equal(t, 0, res.Invalid)
}

// TestParseAutoDetectsRaw verifies auto-detect picks raw for a list.
func TestParseAutoDetectsRaw(t *testing.T) {
	res := Parse("1.2.3.4:8080\n5.6.7.8:3128\n", FormatAuto)
	assert.Equal(t, FormatRaw, res.DetectedFormat)
	assert.Len(t, res.Valid, 2)
}

// TestParseClash auto-detects and parses a clash YAML.
func TestParseClash(t *testing.T) {
	body := "proxies:\n  - name: a\n    type: http\n    server: 1.1.1.1\n    port: 80\n"
	res := Parse(body, FormatAuto)
	assert.Equal(t, FormatClash, res.DetectedFormat)
	require.Len(t, res.Valid, 1)
	assert.Equal(t, "1.1.1.1", res.Valid[0].Host)
}

// TestParseJSON parses a geonode-style JSON.
func TestParseJSON(t *testing.T) {
	body := `{"data":[{"ip":"1.2.3.4","port":8080,"type":["http"]}]}`
	res := Parse(body, FormatJSON)
	assert.Equal(t, FormatJSON, res.DetectedFormat)
	require.Len(t, res.Valid, 1)
	assert.Equal(t, 8080, res.Valid[0].Port)
}

// TestParseJSONAuto verifies auto-detect picks JSON.
func TestParseJSONAuto(t *testing.T) {
	body := `{"data":[{"ip":"1.2.3.4","port":8080}]}`
	res := Parse(body, FormatAuto)
	assert.Equal(t, FormatJSON, res.DetectedFormat)
	assert.Len(t, res.Valid, 1)
}

// TestParseCSV verifies CSV parsing with a header row.
func TestParseCSV(t *testing.T) {
	body := "host,port,scheme\n1.2.3.4,8080,http\n5.6.7.8,3128,socks5\n"
	res := Parse(body, FormatCSV)
	assert.Equal(t, FormatCSV, res.DetectedFormat)
	require.Len(t, res.Valid, 2)
	assert.Equal(t, "socks5", res.Valid[1].Scheme)
}

// TestParseBase64Auto verifies a base64 v2 blob is detected and decoded.
func TestParseBase64Auto(t *testing.T) {
	// base64 of "trojan://pw@1.1.1.1:443\n"
	body := "dHJvamFuOi8vcHdAMS4xLjEuMTo0NDMK"
	res := Parse(body, FormatAuto)
	assert.Equal(t, FormatBase64, res.DetectedFormat)
	require.Len(t, res.Valid, 1)
	assert.Equal(t, "1.1.1.1", res.Valid[0].Host)
	assert.Equal(t, 443, res.Valid[0].Port)
}

// TestParseBase64URIList verifies a raw list of ss/vmess/trojan URIs is detected as base64.
func TestParseBase64URIList(t *testing.T) {
	body := "trojan://secret@10.0.0.1:443\nvmess://eyJhZGQiOiI4LjguOC44IiwicG9ydCI6NDQzfQ==\n"
	res := Parse(body, FormatAuto)
	assert.Equal(t, FormatBase64, res.DetectedFormat)
	assert.GreaterOrEqual(t, len(res.Valid), 1)
}

// TestParseDuplicate verifies duplicate host:port:scheme are counted.
func TestParseDuplicate(t *testing.T) {
	res := Parse("1.2.3.4:8080\n1.2.3.4:8080\n", FormatRaw)
	assert.Len(t, res.Valid, 1)
	assert.Equal(t, 1, res.Duplicate)
}

// TestParseInvalidLine verifies a bad line is reported as invalid with a reason.
func TestParseInvalidLine(t *testing.T) {
	res := Parse("1.2.3.4:notaport\n", FormatRaw)
	assert.Equal(t, 1, res.Invalid)
	require.Len(t, res.Errors, 1)
	assert.NotEmpty(t, res.Errors[0].Reason)
}

// TestParseEmpty verifies empty content yields an empty result.
func TestParseEmpty(t *testing.T) {
	res := Parse("", FormatAuto)
	assert.Equal(t, FormatRaw, res.DetectedFormat)
	assert.Empty(t, res.Valid)
}

// TestParseHardError verifies a malformed clash YAML is reported as one error.
func TestParseHardError(t *testing.T) {
	res := Parse("proxies: [", FormatClash)
	assert.Equal(t, FormatClash, res.DetectedFormat)
	assert.GreaterOrEqual(t, res.Invalid, 1)
	require.Len(t, res.Errors, 1)
}

// TestImport verifies Import saves valid nodes and a manual source record.
func TestImport(t *testing.T) {
	st := store.NewMemStore()
	res, err := Import(context.Background(), st, "1.2.3.4:8080\n5.6.7.8:3128\n", FormatRaw, "manual")
	require.NoError(t, err)
	assert.Equal(t, 2, res.Imported)
	assert.Equal(t, 2, res.Valid)

	srcs, err := st.ListSources(context.Background())
	require.NoError(t, err)
	require.Len(t, srcs, 1)
	assert.Equal(t, "manual", srcs[0].Type)
	assert.Equal(t, 2, srcs[0].NodeCount)
}

// TestImportNoValid verifies an all-invalid import persists nothing.
func TestImportNoValid(t *testing.T) {
	st := store.NewMemStore()
	res, err := Import(context.Background(), st, "bad\n", FormatRaw, "manual")
	require.NoError(t, err)
	assert.Equal(t, 0, res.Imported)
}

// TestImportNilStore verifies a nil store returns an error.
func TestImportNilStore(t *testing.T) {
	_, err := Import(context.Background(), nil, "1.2.3.4:80\n", FormatRaw, "manual")
	assert.Error(t, err)
}

// TestImportPreservesExistingState verifies the H5 fix: re-importing the same
// host:port does NOT clobber a node's accumulated check/lifecycle/traffic
// state. Before the fix, Import called BulkSave directly, which upserts by ID
// and so overwrote every field the node earned through checking and forwarding
// (Alive, Status, LatencyMs, counts, LastCheck, Country, traffic, Enabled, the
// operator-edited Name). After the fix, Import mirrors scheduler.saveFetched:
// it preserves the stored node's check/lifecycle/traffic/identity fields and
// refreshes only source-material (Source/Raw/Username/Password/Transport).
func TestImportPreservesExistingState(t *testing.T) {
	st := store.NewMemStore()
	ctx := context.Background()

	// First import seeds the node fresh.
	res, err := Import(ctx, st, "1.2.3.4:8080\n", FormatRaw, "manual")
	require.NoError(t, err)
	require.Equal(t, 1, res.Imported)

	// Simulate the node earning state through checking + forwarding: patch the
	// stored record directly, then re-import the same content. The earned state
	// must survive the re-import.
	id := model.ProxyID("1.2.3.4", 8080, model.SchemeHTTP)
	existing, err := st.Get(ctx, id)
	require.NoError(t, err)
	existing.Alive = true
	existing.Status = model.StatusHealthy
	existing.LatencyMs = 100
	existing.SpeedKBps = 512.5
	existing.SuccessCount = 5
	existing.FailureCount = 2
	existing.LastCheck = time.Unix(1_700_000_000, 0)
	existing.LastSeen = time.Unix(1_700_000_500, 0)
	existing.Country = "US"
	existing.CountryName = "United States"
	existing.Region = "North America"
	existing.UploadTotal = 1234
	existing.DownloadTotal = 5678
	existing.Enabled = false
	existing.Name = "operator-edited-name"
	existing.Tags = []string{"prod"}
	require.NoError(t, st.Save(ctx, existing))

	// Re-import the same host:port. Source material (Raw) may differ; the earned
	// state above must be preserved.
	res, err = Import(ctx, st, "1.2.3.4:8080\n", FormatRaw, "manual")
	require.NoError(t, err)
	require.Equal(t, 1, res.Imported)

	got, err := st.Get(ctx, id)
	require.NoError(t, err)
	assert.True(t, got.Alive, "Alive preserved across re-import")
	assert.Equal(t, model.StatusHealthy, got.Status, "Status preserved")
	assert.Equal(t, 100, got.LatencyMs, "LatencyMs preserved")
	assert.Equal(t, 512.5, got.SpeedKBps, "SpeedKBps preserved")
	assert.Equal(t, 5, got.SuccessCount, "SuccessCount preserved")
	assert.Equal(t, 2, got.FailureCount, "FailureCount preserved")
	assert.Equal(t, time.Unix(1_700_000_000, 0), got.LastCheck, "LastCheck preserved")
	assert.Equal(t, time.Unix(1_700_000_500, 0), got.LastSeen, "LastSeen preserved")
	assert.Equal(t, "US", got.Country, "Country preserved")
	assert.Equal(t, "United States", got.CountryName, "CountryName preserved")
	assert.Equal(t, "North America", got.Region, "Region preserved")
	assert.Equal(t, uint64(1234), got.UploadTotal, "UploadTotal preserved")
	assert.Equal(t, uint64(5678), got.DownloadTotal, "DownloadTotal preserved")
	assert.False(t, got.Enabled, "Enabled preserved")
	assert.Equal(t, "operator-edited-name", got.Name, "operator-edited Name preserved")
	assert.Equal(t, []string{"prod"}, got.Tags, "Tags preserved")
	// Source-material is refreshed.
	assert.Equal(t, "manual", got.Source, "Source refreshed")
}

// TestDetectFormat covers each branch of the detector.
func TestDetectFormat(t *testing.T) {
	cases := []struct {
		name, content, requested, want string
	}{
		{"explicit raw", "1.2.3.4:80", "raw", "raw"},
		{"clash yaml", "proxies:\n  - x: y", "auto", "clash"},
		{"json object", `{"data":[]}`, "auto", "json"},
		{"json array", `[1,2,3]`, "auto", "json"},
		{"base64 blob", "dHJvamFuOi8vcHdAMS4xLjEuMTo0NDMK", "auto", "base64"},
		{"raw list fallback", "1.2.3.4:80\n", "auto", "raw"},
		{"empty", "", "auto", "raw"},
		{"explicit override", "1.2.3.4:80", "csv", "csv"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, detectFormat(tc.content, tc.requested))
		})
	}
}

// TestLooksBase64 covers the base64 heuristic.
func TestLooksBase64(t *testing.T) {
	assert.True(t, looksBase64("dHJvamFuOi8vcHdAMS4xLjEuMTo0NDMK"))
	assert.False(t, looksBase64("1.2.3.4:8080"))
	assert.False(t, looksBase64("has spaces in it"))
	assert.False(t, looksBase64("short"))
}

// TestAtoiSafe covers the int parser.
func TestAtoiSafe(t *testing.T) {
	assert.Equal(t, 8080, atoiSafe("8080"))
	assert.Equal(t, 0, atoiSafe("notaport"))
	assert.Equal(t, 0, atoiSafe(""))
}

// TestIsCSVHeader covers the header detector.
func TestIsCSVHeader(t *testing.T) {
	assert.True(t, isCSVHeader([]string{"host", "port"}))
	assert.True(t, isCSVHeader([]string{"ip", "port"}))
	assert.False(t, isCSVHeader([]string{"1.2.3.4", "8080"}))
}

// TestTruncateAndLineOf covers the helpers.
func TestTruncateAndLineOf(t *testing.T) {
	long := make([]byte, 200)
	for i := range long {
		long[i] = 'x'
	}
	// truncate returns 120 bytes + the 3-byte "…" rune.
	assert.Equal(t, 123, len(truncate(string(long))))
	assert.Equal(t, 2, lineOf("a\nb\nc", "b"))
	assert.Equal(t, 1, lineOf("a\nb", "z"))
}
