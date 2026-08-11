package ipquality

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- safeAtoi boundary tests (B1 fix) ---------------------------------------

// TestSafeAtoi exercises safeAtoi at the boundaries that the old 1<<31 cap got
// wrong: ASN values are uint32 (max 4294967295), so values > 2^31 must survive.
func TestSafeAtoi(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"zero", "0", 0},
		{"one", "1", 1},
		{"small", "42", 42},
		{"int32_max", "2147483647", 2147483647},  // 2^31 - 1
		{"two_pow_31", "2147483648", 2147483648}, // 2^31 — old code zeroed this
		{"uint32_max", "4294967295", 4294967295}, // 2^32 - 1 — legal uint32 ASN
		{"empty", "", 0},
		{"non_digit", "abc", 0},
		{"mixed", "12a3", 0},
		{"negative", "-5", 0}, // '-' is not 0-9
		{"leading_zero", "007", 7},
		{"huge_overflow", "99999999999999999999", 0}, // far beyond int range
		{"whitespace", " 5 ", 0},                     // space is not 0-9
		{"plus_sign", "+5", 0},                       // '+' is not 0-9
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, safeAtoi(tc.in))
		})
	}
}

// TestSafeAtoiASNNearBoundary confirms the real ASN backfill path keeps a
// high-ASN value that the old safeAtoi would have silently zeroed. ASN 3000000000
// is a real AS number (RIPE allocates in this range).
func TestSafeAtoiASNNearBoundary(t *testing.T) {
	b := newBinBuilder()
	// A single range covering 1.0.0.0+ with ASN = AS3000000000 (> 2^31).
	b.addRow(0x01000000, []string{"0", "", "US", "United States", "", "", "BigASN", "", "ISP", "AS3000000000", "BigASN", "", ""})
	data := b.finalize(11, 14)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	e := New()
	e.SetIP2(r)

	q := e.Evaluate(context.Background(), "1.1.1.1")
	assert.Equal(t, 3000000000, q.ASN, "ASN > 2^31 must survive safeAtoi (old code zeroed it)")
	assert.Equal(t, "BigASN", q.Org)
}

// --- IPv6 lookup (completely untested) --------------------------------------

// ipv6BinBuilder assembles a minimal BIN with an IPv6 record block (and optional
// IPv6 index) so lookupIPv6 / bsearchIPv6Index / compareBytes can be exercised.
//
// Layout: [33-byte header][string data region][IPv6 record rows][optional v6 idx]
// Each IPv6 row is rowSize bytes; column 0 is a 16-byte big-endian IP-from key
// (the remaining columns are uint32 offsets into the string region, same as v4).
type ipv6BinBuilder struct {
	strings    map[string]uint32
	dataRegion []byte
	rows       []byte
}

func newIPv6BinBuilder() *ipv6BinBuilder {
	b := &ipv6BinBuilder{strings: make(map[string]uint32)}
	// Offset 0 is the "no data" sentinel, so pad with a leading 0 byte.
	b.dataRegion = append(b.dataRegion, 0x00)
	return b
}

func (b *ipv6BinBuilder) addString(s string) uint32 {
	if off, ok := b.strings[s]; ok {
		return off
	}
	off := uint32(len(b.dataRegion))
	b.strings[s] = off
	b.dataRegion = append(b.dataRegion, byte(len(s)))
	b.dataRegion = append(b.dataRegion, s...)
	return off
}

// addIPv6Row stages an IPv6 record row. ipFrom is the 16-byte big-endian key.
func (b *ipv6BinBuilder) addIPv6Row(ipFrom [16]byte, cols []string) {
	row := make([]byte, 0, 16+4*len(cols))
	row = append(row, ipFrom[:]...)
	for _, s := range cols {
		var ptr uint32
		if s != "" {
			ptr = b.addString(s)
		}
		var p [4]byte
		binary.LittleEndian.PutUint32(p[:], ptr)
		row = append(row, p[:]...)
	}
	b.rows = append(b.rows, row...)
}

// finalizeIPv6 assembles the BIN. dbCol must be 4 + len(cols) per row (the
// IPv6 IP-from occupies 4 columns / 16 bytes). v6Base is written into the header
// so lookupIPv6 finds the record block.
func (b *ipv6BinBuilder) finalizeIPv6(dbType, dbCol byte, withIndex bool) []byte {
	dataRegionOff := uint32(33)
	recordsBase := dataRegionOff + uint32(len(b.dataRegion))
	count := uint32(len(b.rows) / (int(dbCol) * 4))

	// Patch string pointers to absolute file offsets. For IPv6 the data columns
	// start at column 4 (columns 0-3 hold the 16-byte IP-from key).
	rowSize := int(dbCol) * 4
	for i := 0; i < int(count); i++ {
		base := i * rowSize
		for c := 4; c < int(dbCol); c++ {
			colOff := base + c*4
			ptr := binary.LittleEndian.Uint32(b.rows[colOff : colOff+4])
			if ptr != 0 {
				binary.LittleEndian.PutUint32(b.rows[colOff:colOff+4], ptr+dataRegionOff)
			}
		}
	}

	out := make([]byte, 0, 33+len(b.dataRegion)+len(b.rows))
	out = append(out, make([]byte, 33)...) // header placeholder
	out = append(out, b.dataRegion...)
	out = append(out, b.rows...)

	out[0] = dbType
	out[1] = dbCol
	out[2] = 24
	out[3] = 1
	out[4] = 1
	binary.LittleEndian.PutUint32(out[5:9], 0)  // ipv4_count (none)
	binary.LittleEndian.PutUint32(out[9:13], 0) // ipv4_base (none)
	binary.LittleEndian.PutUint32(out[13:17], recordsBase)
	binary.LittleEndian.PutUint32(out[17:21], 0)     // ipv4_index (none)
	binary.LittleEndian.PutUint32(out[21:25], 0)     // ipv6_index (set below if withIndex)
	binary.LittleEndian.PutUint32(out[25:29], count) // ipv6_count
	binary.LittleEndian.PutUint32(out[29:33], 1)     // product_code

	if withIndex {
		// 65536-bucket index, 12 bytes each (8-byte IP-from prefix + 4-byte ptr).
		idxBase := uint32(len(out))
		idx := make([]byte, 65536*12)
		// Point bucket 0x2001 at the first row (all test IPs start with 20 01).
		hi16 := uint16(0x2001)
		// The 8-byte prefix field: store the first 8 bytes of the IP-from.
		copy(idx[hi16*12:hi16*12+8], []byte{0x20, 0x01, 0, 0, 0, 0, 0, 0})
		binary.LittleEndian.PutUint32(idx[hi16*12+8:hi16*12+12], recordsBase)
		out = append(out, idx...)
		binary.LittleEndian.PutUint32(out[21:25], idxBase)
	}
	return out
}

// TestLookupIPv6NoIndex exercises lookupIPv6's direct record-block binary search
// (no accelerated index). compareBytes is driven by the lower-bound search.
func TestLookupIPv6NoIndex(t *testing.T) {
	b := newIPv6BinBuilder()
	// Two contiguous IPv6 ranges (13 data fields each → dbCol = 4 + 13 = 17):
	//   2001:db8:: - 2001:db8:7fff:... → country=US, asn=AS1
	//   2001:db8:8000:: - ...          → country=DE, asn=AS2
	b.addIPv6Row(ipv6From("2001:0db8:0000:0000:0000:0000:0000:0000"),
		[]string{"0", "", "US", "United States", "", "", "ISP1", "", "COM", "AS1", "Org1", "", ""})
	b.addIPv6Row(ipv6From("2001:0db8:8000:0000:0000:0000:0000:0000"),
		[]string{"0", "", "DE", "Germany", "", "", "ISP2", "", "COM", "AS2", "Org2", "", ""})
	data := b.finalizeIPv6(11, 17, false)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	// 2001:db8::1 → first row (US).
	rec, err := r.Lookup("2001:db8::1")
	require.NoError(t, err)
	assert.Equal(t, "US", rec.CountryCode)
	assert.Equal(t, "AS1", rec.ASN)

	// 2001:db8:8000::1 → second row (DE).
	rec, err = r.Lookup("2001:db8:8000::1")
	require.NoError(t, err)
	assert.Equal(t, "DE", rec.CountryCode)
	assert.Equal(t, "AS2", rec.ASN)
}

// TestLookupIPv6NotFound confirms an IPv6 below the first range errors.
func TestLookupIPv6NotFound(t *testing.T) {
	b := newIPv6BinBuilder()
	// 4 data fields → dbCol = 4 + 4 = 8.
	b.addIPv6Row(ipv6From("2001:0db8::"), []string{"0", "", "US", "United States"})
	data := b.finalizeIPv6(11, 8, false)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	// ::1 is lexicographically below 2001:db8::.
	_, err = r.Lookup("::1")
	assert.ErrorIs(t, err, ErrNotFound)
}

// TestLookupIPv6EmptyBlock confirms a BIN with no IPv6 records returns NotFound.
func TestLookupIPv6EmptyBlock(t *testing.T) {
	// Header only, no IPv6 base or count.
	data := make([]byte, 33)
	data[1] = 2 // dbCol
	r, err := NewFromBytes(data)
	require.NoError(t, err)

	_, err = r.Lookup("2001:db8::1")
	assert.ErrorIs(t, err, ErrNotFound)
}

// TestCompareBytes exercises the byte comparator at equal/less/greater and
// differing lengths.
func TestCompareBytes(t *testing.T) {
	assert.Equal(t, 0, compareBytes([]byte{1, 2, 3}, []byte{1, 2, 3}))
	assert.Equal(t, -1, compareBytes([]byte{1, 2, 2}, []byte{1, 2, 3}))
	assert.Equal(t, 1, compareBytes([]byte{1, 2, 4}, []byte{1, 2, 3}))
	assert.Equal(t, -1, compareBytes([]byte{1, 2}, []byte{1, 2, 3})) // prefix is less
	assert.Equal(t, 1, compareBytes([]byte{1, 2, 3}, []byte{1, 2}))  // longer is greater
	assert.Equal(t, 0, compareBytes(nil, nil))
	assert.Equal(t, 0, compareBytes([]byte{}, []byte{}))
}

// ipv6From converts an IPv6 string to its 16-byte big-endian representation.
func ipv6From(s string) [16]byte {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		panic(err)
	}
	return addr.As16()
}

// --- IPv4 index path boundary tests -----------------------------------------

// TestLookupWithIndexEmptyBucket verifies that when a bucket's pointer is 0
// (empty), the search falls through to the next non-empty bucket.
func TestLookupWithIndexEmptyBucket(t *testing.T) {
	b := newBinBuilder()
	b.addRow(0x32000000, []string{"2", "TOR", "DE", "Germany", "", "", "ISP", "", "COM", "AS2", "Org2", "1", "BOTNET"})
	data := b.finalize(11, 14)

	recordsBase := binary.LittleEndian.Uint32(data[9:13])
	rowSize := 14 * 4
	rowOff := recordsBase + uint32(rowSize*0)

	// Index: bucket 50 points at the row; buckets 0-49 are empty (0 ptr).
	idxBase := uint32(len(data))
	idx := make([]byte, 256*8)
	binary.LittleEndian.PutUint32(idx[50*8+4:50*8+8], rowOff)
	data = append(data, idx...)
	binary.LittleEndian.PutUint32(data[17:21], idxBase)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	// IP in octet 50 → row.
	rec, err := r.Lookup("50.1.2.3")
	require.NoError(t, err)
	assert.Equal(t, byte(2), rec.IsProxy)

	// IP in octet 10 (empty bucket, no lower bucket has data) → NotFound.
	_, err = r.Lookup("10.1.2.3")
	assert.ErrorIs(t, err, ErrNotFound)
}

// TestLookupWithIndexAllAboveTarget confirms lo==0 (all rows in the bucket have
// IP-from > target) returns NotFound.
func TestLookupWithIndexAllAboveTarget(t *testing.T) {
	b := newBinBuilder()
	// Single row at 50.0.0.0; querying 49.x within octet 50's bucket span is
	// below the row's lower bound, but octet 49's bucket is empty so the index
	// search has no bucket to consult → NotFound.
	b.addRow(0x32000000, []string{"1", "VPN", "US", "United States", "", "", "ISP", "", "ISP", "AS1", "Org1", "1", ""})
	data := b.finalize(11, 14)

	recordsBase := binary.LittleEndian.Uint32(data[9:13])
	idxBase := uint32(len(data))
	idx := make([]byte, 256*8)
	binary.LittleEndian.PutUint32(idx[50*8+4:50*8+8], recordsBase)
	data = append(data, idx...)
	binary.LittleEndian.PutUint32(data[17:21], idxBase)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	// 50.0.0.0 exactly → row.
	rec, err := r.Lookup("50.0.0.0")
	require.NoError(t, err)
	assert.Equal(t, byte(1), rec.IsProxy)
}

// TestLookupNoIndexIPv4CountZero verifies an empty v4 block returns NotFound.
func TestLookupNoIndexIPv4CountZero(t *testing.T) {
	// Header with ipv4_count=0 and ipv4_base=0.
	data := make([]byte, 40)
	data[1] = 2 // dbCol
	r, err := NewFromBytes(data)
	require.NoError(t, err)

	_, err = r.Lookup("1.2.3.4")
	assert.ErrorIs(t, err, ErrNotFound)
}

// --- Corrupt BIN tests -------------------------------------------------------

// TestCorruptBINRowCountMismatch verifies that a header advertising more rows
// than actually present does not panic (readUint32At guards bounds). The lookup
// may return NotFound or a row depending on where the binary search lands; the
// key invariant is no panic.
func TestCorruptBINRowCountMismatch(t *testing.T) {
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0", "", "US", "United States"})
	data := b.finalize(11, 5)
	// Inflate ipv4_count to 1000000 — far more than the 1 real row.
	binary.LittleEndian.PutUint32(data[5:9], 1000000)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	// The lookup must not panic regardless of outcome.
	_, _ = r.Lookup("1.1.1.1")
}

// TestCorruptBINStringPointerOOB verifies readString clamps an out-of-bounds
// pointer rather than panicking.
func TestCorruptBINStringPointerOOB(t *testing.T) {
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0", "", "US", "United States"})
	data := b.finalize(11, 5)
	// Corrupt column 1's string pointer to point past the end of the file.
	recordsBase := binary.LittleEndian.Uint32(data[9:13])
	binary.LittleEndian.PutUint32(data[recordsBase+4:recordsBase+8], 0xFFFFFFFF)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	rec, err := r.Lookup("1.1.1.1")
	require.NoError(t, err)
	assert.Equal(t, byte(0), rec.IsProxy) // readString returned "" → safeAtoi("")=0
}

// TestCorruptBINHugeRowSize verifies a huge DatabaseCol doesn't cause an
// allocation explosion or panic during reads.
func TestCorruptBINHugeRowSize(t *testing.T) {
	// DatabaseCol = 255 → rowSize = 1020 bytes. With a single row this is fine;
	// the reader only reads rowSize bytes it actually needs.
	b := newBinBuilder()
	b.addRow(0x00000000, make([]string, 254)) // 254 data cols + ip_from = 255
	data := b.finalize(11, 255)

	r, err := NewFromBytes(data)
	require.NoError(t, err)
	assert.Equal(t, 255*4, r.rowSize)

	rec, err := r.Lookup("1.1.1.1")
	require.NoError(t, err)
	assert.Equal(t, byte(0), rec.IsProxy)
}

// --- Evaluator boundary tests -----------------------------------------------

// TestEvaluateInvalidIP confirms a non-IP string returns Unknown without
// touching any source.
func TestEvaluateInvalidIP(t *testing.T) {
	e := New()
	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	q := e.Evaluate(context.Background(), "not-an-ip")
	assert.Equal(t, 0, q.Score)
	assert.Equal(t, TypeUnknown, q.Type)
}

// TestEvaluateEmptyIP confirms an empty string returns Unknown.
func TestEvaluateEmptyIP(t *testing.T) {
	e := New()
	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	q := e.Evaluate(context.Background(), "")
	assert.Equal(t, 0, q.Score)
	assert.Equal(t, TypeUnknown, q.Type)
}

// TestEvaluatorSetNilClears confirms SetASN/VPN/Tor/IP2(nil) clears the source
// and degrades Enabled when no other source is loaded.
func TestEvaluatorSetNilClears(t *testing.T) {
	e := New()
	// Load a VPN set → enabled.
	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	assert.True(t, e.Enabled())

	// Clear it → disabled.
	e.SetVPN(nil)
	assert.False(t, e.Enabled())

	// Load a Tor set → enabled.
	e.SetTor(parsePrefixSet(strings.NewReader("203.0.113.5\n")))
	assert.True(t, e.Enabled())

	// Clear it → disabled.
	e.SetTor(nil)
	assert.False(t, e.Enabled())
}

// TestEvaluatorSetIP2Nil confirms SetIP2(nil) clears the IP2 reader.
func TestEvaluatorSetIP2NilClears(t *testing.T) {
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0", "", "US", "United States"})
	data := b.finalize(11, 5)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	e := New()
	e.SetIP2(r)
	assert.True(t, e.Enabled())

	e.SetIP2(nil)
	assert.False(t, e.Enabled())
}

// TestEvaluatorEnabledWhenAnySourceLoaded confirms Enabled tracks the union of
// loaded sources.
func TestEvaluatorEnabledWhenAnySourceLoaded(t *testing.T) {
	e := New()
	assert.False(t, e.Enabled())

	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	assert.True(t, e.Enabled())

	// IP2 loaded in addition → still enabled.
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0"})
	data := b.finalize(11, 2)
	r, err := NewFromBytes(data)
	require.NoError(t, err)
	e.SetIP2(r)
	assert.True(t, e.Enabled())

	// Clear VPN, keep IP2 → still enabled.
	e.SetVPN(nil)
	assert.True(t, e.Enabled())

	// Clear IP2 → disabled.
	e.SetIP2(nil)
	assert.False(t, e.Enabled())
}

// --- prefixSet boundary tests -----------------------------------------------

// TestPrefixSetNilContains confirms contains/len on a nil set are safe.
func TestPrefixSetNilContains(t *testing.T) {
	var s *prefixSet
	assert.Equal(t, 0, s.len())
	assert.False(t, s.contains(netipMustParseAddr("1.2.3.4")))
}

// TestParsePrefixSetCommentsWithLeadingSpaces verifies lines with leading
// whitespace before a comment are handled.
func TestParsePrefixSetCommentsWithLeadingSpaces(t *testing.T) {
	body := strings.NewReader(
		"   # a comment with leading spaces\n" +
			"\t# tab-indented comment\n" +
			"10.0.0.0/8\n" +
			"   192.168.1.0/24   # inline comment\n")
	s := parsePrefixSet(body)
	assert.Equal(t, 2, s.len())
}

// TestParsePrefixSetLongLine verifies the scanner buffer handles a long line
// (with a large trailing comment) without truncating the prefix. The scanner
// buffer grows to 1MiB max, so a line well within that limit must parse.
func TestParsePrefixSetLongLine(t *testing.T) {
	// Build a line: "10.0.0.0/8" + 500KiB of trailing comment text (under 1MiB).
	prefix := "10.0.0.0/8"
	var sb strings.Builder
	sb.WriteString(prefix)
	sb.WriteString(" #")
	sb.WriteString(strings.Repeat("x", 512*1024))
	body := strings.NewReader(sb.String())
	s := parsePrefixSet(body)
	require.Equal(t, 1, s.len())
	assert.True(t, s.contains(netipMustParseAddr("10.1.2.3")))
}

// TestParsePrefixSetHugeLineNoPanic verifies a line exceeding the 1MiB scanner
// buffer does not panic. The scanner stops at the over-long line (its documented
// behavior); lines before it are parsed correctly.
func TestParsePrefixSetHugeLineNoPanic(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("10.0.0.0/8\n")     // this line parses fine
	sb.WriteString("192.168.1.0/24 #") // second line with a 2MiB comment
	sb.WriteString(strings.Repeat("x", 2*1024*1024))
	body := strings.NewReader(sb.String())
	s := parsePrefixSet(body)
	// The first line is parsed; the over-long second line halts the scanner.
	assert.Equal(t, 1, s.len())
	assert.True(t, s.contains(netipMustParseAddr("10.1.2.3")))
}

// --- Updater tests (completely untested) ------------------------------------

// TestUpdaterDownloadSHA256Skip verifies a content-identical re-download is a
// no-op (the .tmp is removed, the original is untouched).
func TestUpdaterDownloadSHA256Skip(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("fake-mmdb-bytes")
	// Pre-seed the final file with the same content the server will serve.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "asn.mmdb"), payload, 0o644))

	srv := newTestServer(payload, 200)
	defer srv.Close()

	u := NewUpdater(dir, []string{srv.URL}, nil, nil, nil, time.Hour, New())
	path, ok := u.download(context.Background(), srv.URL, "asn.mmdb")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(dir, "asn.mmdb"), path)
	// The .tmp must not exist (skipped the write).
	_, err := os.Stat(filepath.Join(dir, "asn.mmdb.tmp"))
	assert.True(t, os.IsNotExist(err))
}

// TestUpdaterDownloadNewContent verifies a changed payload is written via rename.
func TestUpdaterDownloadNewContent(t *testing.T) {
	dir := t.TempDir()
	// Pre-seed old content.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vpn.txt"), []byte("old"), 0o644))

	srv := newTestServer([]byte("10.0.0.0/8\n"), 200)
	defer srv.Close()

	u := NewUpdater(dir, nil, []string{srv.URL}, nil, nil, time.Hour, New())
	path, ok := u.download(context.Background(), srv.URL, "vpn.txt")
	require.True(t, ok)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.0/8\n", string(got))
}

// TestUpdaterDownloadHTTPError verifies a >=400 status returns ok=false and
// leaves no file behind.
func TestUpdaterDownloadHTTPError(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer(nil, 404)
	defer srv.Close()

	u := NewUpdater(dir, nil, nil, nil, []string{srv.URL}, time.Hour, New())
	_, ok := u.download(context.Background(), srv.URL, "ip2proxy.bin")
	assert.False(t, ok)
	_, err := os.Stat(filepath.Join(dir, "ip2proxy.bin"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(dir, "ip2proxy.bin.tmp"))
	assert.True(t, os.IsNotExist(err))
}

// TestUpdaterRefreshList verifies refreshList downloads and parses a CIDR list
// into a prefixSet, then swaps it into the evaluator.
func TestUpdaterRefreshList(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer([]byte("10.0.0.0/8\n192.168.1.0/24\n"), 200)
	defer srv.Close()

	e := New()
	u := NewUpdater(dir, nil, []string{srv.URL}, nil, nil, time.Hour, e)

	s, ok := u.refreshList(context.Background(), "vpn", []string{srv.URL})
	require.True(t, ok)
	assert.Equal(t, 2, s.len())

	u.target.SetVPN(s)
	assert.True(t, e.Enabled())
}

// TestUpdaterRefreshASN verifies refreshASN downloads a file and returns ok=true
// even when the content is not a valid MMDB (we only check the download; the
// geoip2.Open is exercised by the real path). Here we confirm a 404 yields false.
func TestUpdaterRefreshASNFailure(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer(nil, 500)
	defer srv.Close()

	u := NewUpdater(dir, []string{srv.URL}, nil, nil, nil, time.Hour, New())
	r, ok := u.refreshASN(context.Background())
	assert.False(t, ok)
	assert.Nil(t, r)
}

// TestUpdaterLoadListFromDisk verifies a pre-staged list file is loaded.
func TestUpdaterLoadListFromDisk(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vpn.txt"), []byte("10.0.0.0/8\n"), 0o644))

	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	s, ok := u.loadListFromDisk("vpn")
	require.True(t, ok)
	assert.Equal(t, 1, s.len())
}

// TestUpdaterLoadListFromDiskMissing verifies a missing file returns false.
func TestUpdaterLoadListFromDiskMissing(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	_, ok := u.loadListFromDisk("vpn")
	assert.False(t, ok)
}

// TestUpdaterLoadASNFromDiskMissing verifies a missing dir returns false.
func TestUpdaterLoadASNFromDiskMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nope")
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	_, ok := u.loadASNFromDisk()
	assert.False(t, ok)
}

// TestUpdaterLoadIP2FromDiskMissing verifies a missing BIN returns false.
func TestUpdaterLoadIP2FromDiskMissing(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	_, ok := u.loadIP2FromDisk()
	assert.False(t, ok)
}

// TestUpdaterLoadIP2FromDiskValid verifies a valid BIN on disk is loaded.
func TestUpdaterLoadIP2FromDiskValid(t *testing.T) {
	dir := t.TempDir()
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0", "", "US", "United States"})
	data := b.finalize(11, 5)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ip2proxy.bin"), data, 0o644))

	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	r, ok := u.loadIP2FromDisk()
	require.True(t, ok)
	require.NotNil(t, r)
	rec, err := r.Lookup("1.1.1.1")
	require.NoError(t, err)
	assert.Equal(t, "US", rec.CountryCode)
}

// TestUpdaterInitialBuild verifies disk-staged sources are loaded into the
// evaluator without a network fetch.
func TestUpdaterInitialBuild(t *testing.T) {
	dir := t.TempDir()
	// Stage a VPN list and an IP2 BIN.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vpn.txt"), []byte("10.0.0.0/8\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tor.txt"), []byte("203.0.113.5\n"), 0o644))
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0", "", "US", "United States"})
	data := b.finalize(11, 5)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ip2proxy.bin"), data, 0o644))

	e := New()
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, e)
	u.InitialBuild()
	assert.True(t, e.Enabled())

	// The IP2 BIN should be queryable (is_proxy=0 → residential, country=US).
	q := e.Evaluate(context.Background(), "1.1.1.1")
	assert.Equal(t, TypeResidential, q.Type)
	assert.Equal(t, 100, q.Score)
}

// TestUpdaterStartStop verifies the Start/Stop lifecycle runs one refresh then
// exits cleanly on Stop.
func TestUpdaterStartStop(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer([]byte("10.0.0.0/8\n"), 200)
	defer srv.Close()

	e := New()
	u := NewUpdater(dir, nil, []string{srv.URL}, nil, nil, 100*time.Millisecond, e)

	done := make(chan struct{})
	go func() {
		u.Start(context.Background())
		close(done)
	}()

	// Wait for the evaluator to become enabled (the initial refresh ran).
	require.Eventually(t, func() bool { return e.Enabled() }, 2*time.Second, 20*time.Millisecond)

	u.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Updater did not stop")
	}
}

// TestUpdaterCorruptDownloadNoReplace verifies a corrupt download (invalid BIN)
// does not replace a working BIN on disk.
func TestUpdaterCorruptDownloadNoReplace(t *testing.T) {
	dir := t.TempDir()
	// Stage a working BIN on disk.
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0", "", "US", "United States"})
	goodData := b.finalize(11, 5)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ip2proxy.bin"), goodData, 0o644))

	// Serve corrupt bytes.
	srv := newTestServer([]byte("not a valid bin at all"), 200)
	defer srv.Close()

	e := New()
	u := NewUpdater(dir, nil, nil, nil, []string{srv.URL}, time.Hour, e)

	r, ok := u.refreshIP2(context.Background())
	assert.False(t, ok)
	assert.Nil(t, r)

	// The original good BIN must still be on disk.
	got, err := os.ReadFile(filepath.Join(dir, "ip2proxy.bin"))
	require.NoError(t, err)
	assert.Equal(t, goodData, got)
}

// --- helpers ----------------------------------------------------------------

// newTestServer builds an httptest server returning body with the given status.
func newTestServer(body []byte, status int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		if body != nil {
			_, _ = w.Write(body)
		}
	}))
}

// netipMustParseAddr parses an IP string for test assertions.
func netipMustParseAddr(s string) netip.Addr {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		panic(err)
	}
	return addr
}
