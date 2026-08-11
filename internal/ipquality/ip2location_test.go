package ipquality

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// buildTestBIN constructs an in-memory IP2Proxy-style BIN file with a header and
// a small set of IPv4 records, so the reader's lookup logic can be exercised
// without a real (multi-megabyte) LITE database.
//
// Layout produced (all little-endian):
//
//	[header: 33 bytes]
//	[string data region: length-prefixed UTF-8 strings, referenced by row columns]
//	[IPv4 record rows: rowSize × count, column 0 = IP-from (uint32 BE-in-LE-field),
//	 remaining columns = uint32 offsets into the string region (0 = no data)]
//
// The header's ipv4_base_addr points at the first record row; ipv4_index_base_addr
// is 0 (no accelerated index) so lookup uses the direct record-block binary search.
// A separate builder (buildTestBINWithIndex) produces an indexed file.
type binBuilder struct {
	header     []byte            // 33-byte header placeholder
	strings    map[string]uint32 // dedup string -> offset (relative to dataRegion start)
	dataRegion []byte            // length-prefixed UTF-8 strings
	rows       []byte            // record rows (column 0 = IP-from, rest = offsets into dataRegion)
}

func newBinBuilder() *binBuilder {
	b := &binBuilder{
		header:  make([]byte, 33),
		strings: make(map[string]uint32),
	}
	// Pad the data region with a leading 0x00 byte so the first real string's
	// offset is never 0 — offset 0 is reserved as the "no data" sentinel in the
	// BIN row format, so a genuine string at offset 0 would be misread as empty.
	b.dataRegion = append(b.dataRegion, 0x00)
	return b
}

// addString appends a length-prefixed string to the data region (if not already
// present) and returns its offset relative to the start of the data region.
func (b *binBuilder) addString(s string) uint32 {
	if off, ok := b.strings[s]; ok {
		return off
	}
	off := uint32(len(b.dataRegion))
	b.strings[s] = off
	b.dataRegion = append(b.dataRegion, byte(len(s)))
	b.dataRegion = append(b.dataRegion, s...)
	return off
}

// addRow stages an IPv4 record row. ipFrom is the uint32 IP-from key; cols are
// the string payloads for each data column (column 0 is the IP-from, columns
// 1..n reference strings). An empty string in cols means "no data" (offset 0).
// The first col in cols maps to column 1 (is_proxy), etc.
func (b *binBuilder) addRow(ipFrom uint32, cols []string) {
	row := make([]byte, 0, 4+4*len(cols))
	// Column 0: IP-from stored as a little-endian uint32 of the network-order
	// value (the same encoding the reader's ipToUint32 produces).
	var ipBytes [4]byte
	binary.LittleEndian.PutUint32(ipBytes[:], ipFrom)
	row = append(row, ipBytes[:]...)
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

// finalize assembles the complete BIN: header + data region (strings) + record
// rows, and writes the header fields. The data region is placed right after the
// 33-byte header, and the record rows follow it; ipv4_base_addr points at the
// first record row. String offsets (relative to the data region start) are turned
// into absolute file offsets by adding the data region's file offset.
func (b *binBuilder) finalize(dbType, dbCol byte) []byte {
	dataRegionOff := uint32(33)
	recordsBase := dataRegionOff + uint32(len(b.dataRegion))
	count := uint32(len(b.rows) / (int(dbCol) * 4))

	// Patch string pointers in the rows: they currently hold offsets relative to
	// the data region start; add dataRegionOff to make them absolute file offsets.
	rowSize := int(dbCol) * 4
	for i := 0; i < int(count); i++ {
		base := i * rowSize
		for c := 1; c < int(dbCol); c++ {
			colOff := base + c*4
			ptr := binary.LittleEndian.Uint32(b.rows[colOff : colOff+4])
			if ptr != 0 {
				binary.LittleEndian.PutUint32(b.rows[colOff:colOff+4], ptr+dataRegionOff)
			}
		}
	}

	out := make([]byte, 0, 33+len(b.dataRegion)+len(b.rows))
	out = append(out, b.header...)
	out = append(out, b.dataRegion...)
	out = append(out, b.rows...)

	// Fill header.
	out[0] = dbType
	out[1] = dbCol
	out[2] = 24 // year (2024)
	out[3] = 1  // month
	out[4] = 1  // day
	binary.LittleEndian.PutUint32(out[5:9], count)
	binary.LittleEndian.PutUint32(out[9:13], recordsBase)
	binary.LittleEndian.PutUint32(out[13:17], 0) // ipv6_base_addr (none)
	binary.LittleEndian.PutUint32(out[17:21], 0) // ipv4_index_base_addr (none)
	binary.LittleEndian.PutUint32(out[21:25], 0) // ipv6_index_base_addr (none)
	binary.LittleEndian.PutUint32(out[25:29], 0) // ipv6_count
	binary.LittleEndian.PutUint32(out[29:33], 1) // product_code = IP2Proxy
	return out
}

// TestParseHeader verifies the header decoder reads every field correctly.
func TestParseHeader(t *testing.T) {
	b := newBinBuilder()
	// One record with a single data column.
	b.addRow(0x01020304, []string{"1"}) // 1.2.3.4, is_proxy=1
	data := b.finalize(11, 2)

	r, err := NewFromBytes(data)
	require.NoError(t, err)
	h := r.Header()
	assert.Equal(t, byte(11), h.DatabaseType)
	assert.Equal(t, byte(2), h.DatabaseCol)
	assert.Equal(t, byte(24), h.Year)
	assert.Equal(t, byte(1), h.Month)
	assert.Equal(t, byte(1), h.Day)
	assert.Equal(t, uint32(1), h.IPv4Count)
	assert.Greater(t, h.IPv4Base, uint32(33)) // header + data region
	assert.Equal(t, uint32(1), h.ProductCode)
	assert.Equal(t, 8, r.rowSize) // 2 cols × 4 bytes
}

// TestLookupNoIndex exercises the direct record-block binary search (no
// accelerated index). The test BIN has overlapping-contiguous IPv4 ranges so we
// can verify the "find the last row whose IP-from <= target" semantics.
func TestLookupNoIndex(t *testing.T) {
	b := newBinBuilder()
	// PX11 (dbType=11, 13 columns). Build 4 contiguous ranges:
	//   0.0.0.0 - 9.255.255.255   → is_proxy=0, country=US, asn=AS1
	//   10.0.0.0 - 49.255.255.255 → is_proxy=1 (VPN), country=US, asn=AS2
	//   50.0.0.0 - 99.255.255.255 → is_proxy=0, country=DE, asn=AS3
	//   100.0.0.0 - 255.255.255.255 → is_proxy=2 (TOR), country=JP, asn=AS4
	// IP-from keys are the lower bounds as uint32 (big-endian network order).
	rows := []struct {
		from uint32
		cols []string
	}{
		{0x00000000, []string{"0", "PUB", "US", "United States", "", "", "ISP1", "", "COM", "AS1", "Org1", "1", ""}},
		{0x0A000000, []string{"1", "VPN", "US", "United States", "", "", "ISP2", "", "ISP", "AS2", "Org2", "1", "SPAM"}},
		{0x32000000, []string{"0", "", "DE", "Germany", "", "", "ISP3", "", "COM", "AS3", "Org3", "", ""}},
		{0x64000000, []string{"2", "TOR", "JP", "Japan", "", "", "ISP4", "", "ISP", "AS4", "Org4", "1", "BOTNET"}},
	}
	for _, row := range rows {
		b.addRow(row.from, row.cols)
	}
	data := b.finalize(11, 14) // 14 cols = ip_from + 13 fields

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	// 1.1.1.1 (0x01010101) → first row (0 - 9.x).
	rec, err := r.Lookup("1.1.1.1")
	require.NoError(t, err)
	assert.Equal(t, byte(0), rec.IsProxy)
	assert.Equal(t, "US", rec.CountryCode)
	assert.Equal(t, "United States", rec.Country)
	assert.Equal(t, "AS1", rec.ASN)
	assert.Equal(t, "Org1", rec.ASName)
	assert.Equal(t, "COM", rec.UsageType)

	// 10.5.6.7 (0x0A050607) → second row (VPN).
	rec, err = r.Lookup("10.5.6.7")
	require.NoError(t, err)
	assert.Equal(t, byte(1), rec.IsProxy)
	assert.Equal(t, "VPN", rec.ProxyType)
	assert.Equal(t, "AS2", rec.ASN)
	assert.Equal(t, "SPAM", rec.Threat)

	// 50.1.2.3 (0x32010203) → third row (Germany).
	rec, err = r.Lookup("50.1.2.3")
	require.NoError(t, err)
	assert.Equal(t, byte(0), rec.IsProxy)
	assert.Equal(t, "DE", rec.CountryCode)
	assert.Equal(t, "Germany", rec.Country)
	assert.Equal(t, "AS3", rec.ASN)

	// 200.1.2.3 (0xC8010203) → fourth row (Tor).
	rec, err = r.Lookup("200.1.2.3")
	require.NoError(t, err)
	assert.Equal(t, byte(2), rec.IsProxy)
	assert.Equal(t, "TOR", rec.ProxyType)
	assert.Equal(t, "JP", rec.CountryCode)
	assert.Equal(t, "BOTNET", rec.Threat)

	// Exact lower-bound IP (10.0.0.0) → second row.
	rec, err = r.Lookup("10.0.0.0")
	require.NoError(t, err)
	assert.Equal(t, byte(1), rec.IsProxy)
	assert.Equal(t, "VPN", rec.ProxyType)
}

// TestLookupNotFound ensures an IP below the first range's lower bound returns
// ErrNotFound.
func TestLookupNotFound(t *testing.T) {
	b := newBinBuilder()
	// First range starts at 10.0.0.0, so 1.0.0.0 is below it.
	b.addRow(0x0A000000, []string{"1", "VPN", "US", "United States", "", "", "ISP", "", "ISP", "AS1", "Org1", "1", ""})
	data := b.finalize(11, 14)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	_, err = r.Lookup("1.0.0.0")
	assert.ErrorIs(t, err, ErrNotFound)
}

// TestLookupWithIndex verifies the accelerated IPv4 index path. The index block
// has 256 buckets (8 bytes each: 4-byte from-IP + 4-byte pointer); the pointer
// for octet N points at the first record row whose first octet is N.
func TestLookupWithIndex(t *testing.T) {
	// Use the builder to assemble header + data region + record rows correctly,
	// then append a 256-bucket index block and patch the header to point at it.
	b := newBinBuilder()
	b.addRow(0x0A000000, []string{"1", "VPN", "US", "United States", "", "", "ISP1", "", "ISP", "AS1", "Org1", "1", ""})
	b.addRow(0x32000000, []string{"2", "TOR", "DE", "Germany", "", "", "ISP2", "", "COM", "AS2", "Org2", "1", "BOTNET"})
	data := b.finalize(11, 14)

	// Read back the records base + count from the built header to compute row
	// offsets for the index.
	recordsBase := binary.LittleEndian.Uint32(data[9:13])
	rowSize := 14 * 4
	row1Off := recordsBase                   // first row
	row2Off := recordsBase + uint32(rowSize) // second row

	// Append the 256-bucket index block (8 bytes each).
	idxBase := uint32(len(data))
	idx := make([]byte, 256*8)
	// Bucket 10 → row1.
	binary.LittleEndian.PutUint32(idx[10*8:10*8+4], 0x0A000000)
	binary.LittleEndian.PutUint32(idx[10*8+4:10*8+8], row1Off)
	// Bucket 50 → row2.
	binary.LittleEndian.PutUint32(idx[50*8:50*8+4], 0x32000000)
	binary.LittleEndian.PutUint32(idx[50*8+4:50*8+8], row2Off)
	data = append(data, idx...)

	// Patch header: ipv4_index_base_addr = idxBase.
	binary.LittleEndian.PutUint32(data[17:21], idxBase)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	// 10.5.6.7 → row1 (VPN).
	rec, err := r.Lookup("10.5.6.7")
	require.NoError(t, err)
	assert.Equal(t, byte(1), rec.IsProxy)
	assert.Equal(t, "VPN", rec.ProxyType)
	assert.Equal(t, "US", rec.CountryCode)

	// 50.1.2.3 → row2 (Tor, Germany).
	rec, err = r.Lookup("50.1.2.3")
	require.NoError(t, err)
	assert.Equal(t, byte(2), rec.IsProxy)
	assert.Equal(t, "TOR", rec.ProxyType)
	assert.Equal(t, "DE", rec.CountryCode)
	assert.Equal(t, "Germany", rec.Country)
	assert.Equal(t, "BOTNET", rec.Threat)
}

// TestLookupInvalidIP confirms a malformed IP string errors rather than panic.
func TestLookupInvalidIP(t *testing.T) {
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0"})
	data := b.finalize(11, 2)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	_, err = r.Lookup("not-an-ip")
	assert.Error(t, err)
	assert.False(t, errors.Is(err, ErrNotFound))
}

// TestNewFromBytesTooSmall verifies the minimum-size guard.
func TestNewFromBytesTooSmall(t *testing.T) {
	_, err := NewFromBytes(make([]byte, 10))
	assert.Error(t, err)
}

// TestNewFromBytesZeroCols verifies a zero column count is rejected.
func TestNewFromBytesZeroCols(t *testing.T) {
	data := make([]byte, 40)
	// header byte 1 (database_column) = 0
	_, err := NewFromBytes(data)
	assert.Error(t, err)
}

// TestClose verifies the reader is unusable after Close.
func TestClose(t *testing.T) {
	b := newBinBuilder()
	b.addRow(0x00000000, []string{"0"})
	data := b.finalize(11, 2)

	r, err := NewFromBytes(data)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	_, err = r.Lookup("1.1.1.1")
	assert.Error(t, err)
}

// TestEvaluateWithIP2 verifies the Evaluator uses the IP2Proxy BIN to refine
// the proxy/vpn/tor classification and to backfill ASN/org when no ASN MMDB is
// loaded.
func TestEvaluateWithIP2(t *testing.T) {
	b := newBinBuilder()
	// Three contiguous ranges:
	//   1.0.0.0 - 9.x   → is_proxy=1 (proxy), country=US, asn=AS100, org=ProxyCo
	//   10.0.0.0 - 49.x → is_proxy=4 (Tor), proxy_type=TOR, country=DE
	//   50.0.0.0 - 99.x → is_proxy=5 (hosting), proxy_type=VPN, asn=AS200, org=HostingInc
	//   100.0.0.0+      → is_proxy=0 (residential), country=JP
	b.addRow(0x01000000, []string{"1", "PUB", "US", "United States", "", "", "ProxyCo", "", "ISP", "AS100", "ProxyCo", "", ""})
	b.addRow(0x0A000000, []string{"4", "TOR", "DE", "Germany", "", "", "", "", "ISP", "", "", "", ""})
	b.addRow(0x32000000, []string{"5", "VPN", "US", "United States", "", "", "HostingInc", "", "ISP", "AS200", "HostingInc", "", ""})
	b.addRow(0x64000000, []string{"0", "", "JP", "Japan", "", "", "JapanTelecom", "", "ISP", "AS300", "JapanTelecom", "", ""})
	data := b.finalize(11, 14)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	e := New()
	e.SetIP2(r)
	require.True(t, e.Enabled())

	// 1.1.1.1 → proxy (is_proxy=1), ASN backfilled from BIN (AS100 / ProxyCo).
	q := e.Evaluate(context.Background(), "1.1.1.1")
	assert.Equal(t, TypeProxy, q.Type)
	assert.Equal(t, 50, q.Score)
	assert.Equal(t, 100, q.ASN)
	assert.Equal(t, "ProxyCo", q.Org)

	// 10.5.6.7 → Tor (is_proxy=4), most severe.
	q = e.Evaluate(context.Background(), "10.5.6.7")
	assert.Equal(t, TypeTor, q.Type)
	assert.Equal(t, 15, q.Score)

	// 50.1.2.3 → hosting/proxy + proxy_type=VPN → VPN wins (lower score).
	q = e.Evaluate(context.Background(), "50.1.2.3")
	assert.Equal(t, TypeVPN, q.Type)
	assert.Equal(t, 30, q.Score)
	assert.Equal(t, "HostingInc", q.Org)

	// 200.1.2.3 → residential (is_proxy=0).
	q = e.Evaluate(context.Background(), "200.1.2.3")
	assert.Equal(t, TypeResidential, q.Type)
	assert.Equal(t, 100, q.Score)
	assert.Equal(t, "JapanTelecom", q.Org)
}
