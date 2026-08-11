package ipquality

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"sync"
)

// IP2Location BIN format reader.
//
// The IP2Location BIN database is a private, fixed-structure binary format
// supporting random-access IP lookups via a binary search over an in-memory
// copy of the file. Two product families share the SAME container format and
// differ only in how many columns each record row carries:
//
//   - IP2Location (geo): DB1..DB26 — country/region/city/etc.
//   - IP2Proxy      (proxy): PX1..PX11 — is_proxy/proxy_type/country/asn/threat/etc.
//
// This reader targets the IP2Proxy PX11 LITE BIN (the user-selected product):
// proxy/VPN detection with country, ASN, AS name, usage type and threat. Because
// the container is identical, the reader works for any PX* or DB* file — it
// simply reads as many columns as the header advertises and decodes the ones it
// knows.
//
// Format reference (IP2Location official documentation):
//
//	Header (from offset 0, little-endian):
//	  byte 0:     database_type      (1=Country DB1 … 11=PX11; product family)
//	  byte 1:     database_column    (number of 4-byte columns per record row)
//	  byte 2:     database_year       (year - 2000)
//	  byte 3:     database_month
//	  byte 4:     database_day
//	  byte 5-8:   ipv4_count         (uint32 LE: number of IPv4 records)
//	  byte 9-12:  ipv4_base_addr     (uint32 LE: file offset of first IPv4 row)
//	  byte 13-16: ipv6_base_addr     (uint32 LE: file offset of first IPv6 row)
//	  byte 17-20: ipv4_index_base_addr (uint32 LE: IPv4 index block; 0 = no index)
//	  byte 21-24: ipv6_index_base_addr (uint32 LE: IPv6 index block; 0 = no index)
//	  byte 25-28: database_count / ipv6_count (uint32 LE: number of IPv6 records)
//	  byte 29-32: product_code       (uint32 LE: 0 = IP2Location, 1 = IP2Proxy, …)
//
//	Record row: database_column × 4 bytes (little-endian uint32 per column).
//	  - column 0 (first) holds the range's IP-from (lower bound).
//	  - remaining columns are either 0 (no data) or a uint32 offset into the file's
//	    string/data region. At that offset: byte 0 = string length L, bytes 1..L =
//	    UTF-8 payload (NOT NUL-terminated).
//
//	IPv4 lookup (indexed): convert IP to uint32 (big-endian / network order). The
//	IPv4 index block at ipv4_index_base_addr has 256 buckets keyed by the IP's
//	first octet; each bucket is 8 bytes (4-byte from-IP + 4-byte pointer) and the
//	pointer gives the file offset of the first record row with that first octet.
//	Binary-search the record rows between this bucket's pointer and the next
//	bucket's pointer for the last row whose IP-from <= target.
//
//	IPv4 lookup (no index): binary-search ipv4_base_addr directly over ipv4_count
//	rows; find the LAST row whose IP-from <= target, read that row's columns.
//
//	IPv6 lookup: identical, but IP keys are 16 bytes and the IPv6 index block has
//	65536 buckets keyed by the first 16 bits (each bucket 12 bytes: 8-byte IP-from
//	prefix + 4-byte pointer).
//
// Implemented fields (PX11): IsProxy, ProxyType, CountryCode, Country, Region,
// City, ISP, Domain, UsageType, ASN, ASName, LastSeen, Threat. For PX files with
// fewer columns the absent fields read as "". For DB (geo) files, IsProxy /
// ProxyType / Threat are meaningless and read as 0/"".
//
// The reader loads the whole BIN into memory once (PX11 LITE is ~50-100 MiB) so
// lookups are lock-free pointer reads with no syscall per query. This is the same
// trade-off the geo MMDB federation already makes.

// BinHeader is the parsed metadata from the first bytes of an IP2Location BIN
// file. Fields are exposed for diagnostics (logged on load).
type BinHeader struct {
	DatabaseType byte // 1..11; PX11 = 11
	DatabaseCol  byte // number of 4-byte columns per record row
	Year         byte // year - 2000
	Month        byte
	Day          byte
	IPv4Count    uint32
	IPv4Base     uint32 // file offset of first IPv4 record row
	IPv6Base     uint32 // file offset of first IPv6 record row (0 if no IPv6 data)
	IPv4IdxBase  uint32 // IPv4 index block offset (0 = no accelerated index)
	IPv6IdxBase  uint32 // IPv6 index block offset (0 = no accelerated index)
	IPv6Count    uint32
	ProductCode  uint32 // 0 = IP2Location, 1 = IP2Proxy
}

// Record is a single IP2Proxy PX11 lookup result. Fields not present in the
// loaded file (e.g. a PX1 file has no ASN) read as their zero value.
type Record struct {
	IsProxy     byte   // 0=not proxy, 1=proxy, 2=SOCKS, 3=HTTPS proxy, 4=Tor, 5=hosting/proxy
	ProxyType   string // e.g. "VPN", "TOR", "DCH", "PUB", "WEB"
	CountryCode string // 2-letter ISO code
	Country     string // full country name (when available)
	Region      string
	City        string
	ISP         string
	Domain      string
	UsageType   string // e.g. "COM" commercial, "ORG", "GOV", "MIL", "EDU", "LIB", "CDN", "ISP", "MOB", "SES", "RSV"
	ASN         string // AS number as text ("AS1234")
	ASName      string // AS organization name
	LastSeen    string // days since last seen (text)
	Threat      string // threat category labels
}

// Reader is an in-memory IP2Location BIN reader. Open with Open(path) or
// NewFromBytes(data); query with Lookup(ip). Safe for concurrent use after
// load — all state is read-only.
type Reader struct {
	mu      sync.RWMutex
	data    []byte
	header  BinHeader
	rowSize int // header.DatabaseCol * 4
	loaded  bool
}

// Open reads and parses an IP2Location BIN file at path.
func Open(path string) (*Reader, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ip2location: read %s: %w", path, err)
	}
	return NewFromBytes(data)
}

// NewFromBytes parses an already-loaded BIN byte slice. The slice is retained
// (not copied); callers must not mutate it after handoff.
func NewFromBytes(data []byte) (*Reader, error) {
	r := &Reader{data: data}
	if err := r.parseHeader(); err != nil {
		return nil, err
	}
	r.rowSize = int(r.header.DatabaseCol) * 4
	if r.rowSize <= 0 {
		return nil, errors.New("ip2location: header column count is 0")
	}
	r.loaded = true
	return r, nil
}

// parseHeader reads the fixed header from the first bytes of data.
func (r *Reader) parseHeader() error {
	const minHeader = 33
	if len(r.data) < minHeader {
		return fmt.Errorf("ip2location: file too small (%d bytes, need >= %d)", len(r.data), minHeader)
	}
	d := r.data
	r.header.DatabaseType = d[0]
	r.header.DatabaseCol = d[1]
	r.header.Year = d[2]
	r.header.Month = d[3]
	r.header.Day = d[4]
	r.header.IPv4Count = binary.LittleEndian.Uint32(d[5:9])
	r.header.IPv4Base = binary.LittleEndian.Uint32(d[9:13])
	r.header.IPv6Base = binary.LittleEndian.Uint32(d[13:17])
	r.header.IPv4IdxBase = binary.LittleEndian.Uint32(d[17:21])
	r.header.IPv6IdxBase = binary.LittleEndian.Uint32(d[21:25])
	r.header.IPv6Count = binary.LittleEndian.Uint32(d[25:29])
	r.header.ProductCode = binary.LittleEndian.Uint32(d[29:33])
	return nil
}

// Header returns the parsed BIN header (for logging / diagnostics).
func (r *Reader) Header() BinHeader {
	return r.header
}

// Lookup queries ip. Returns ErrNotFound when the IP is not in any record range.
func (r *Reader) Lookup(ip string) (Record, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.loaded {
		return Record{}, errors.New("ip2location: reader not loaded")
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return Record{}, fmt.Errorf("ip2location: parse ip %q: %w", ip, err)
	}
	if addr.Is4() && !addr.Is4In6() {
		return r.lookupIPv4(ipToUint32(addr))
	}
	return r.lookupIPv6(addr.As16())
}

// ErrNotFound is returned when no record covers the queried IP.
var ErrNotFound = errors.New("ip2location: ip not found in any range")

// lookupIPv4 resolves an IPv4 address (as a uint32 in big-endian / network
// order, matching the IP-from keys stored in the BIN file).
func (r *Reader) lookupIPv4(ip uint32) (Record, error) {
	// Accelerated index path: use the 256-bucket index to bound the search.
	if r.header.IPv4IdxBase != 0 && int(r.header.IPv4IdxBase) < len(r.data) {
		rowOff, ok := r.bsearchIPv4Index(ip)
		if !ok {
			return Record{}, ErrNotFound
		}
		return r.readRow(rowOff)
	}
	// No index: binary-search the record block directly.
	if r.header.IPv4Count == 0 || r.header.IPv4Base == 0 {
		return Record{}, ErrNotFound
	}
	base := int(r.header.IPv4Base)
	rowSize := r.rowSize
	n := int(r.header.IPv4Count)
	// Lower-bound search: lo converges to the first index whose IP-from > ip
	// (the row AFTER the matching range), or n if all rows have IP-from <= ip.
	lo, hi := 0, n
	for lo < hi {
		mid := lo + (hi-lo)/2
		from, ok := r.readUint32At(base + mid*rowSize)
		if !ok {
			return Record{}, ErrNotFound
		}
		if from <= ip {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	// lo == 0 means even the first row's IP-from > ip → target is below all ranges.
	if lo == 0 {
		return Record{}, ErrNotFound
	}
	return r.readRow(base + (lo-1)*rowSize)
}

// bsearchIPv4Index uses the 256-bucket index block (8 bytes each: 4-byte from-IP
// + 4-byte pointer) to bound a binary search over the record rows. The pointer
// gives the file offset of the first record row with that first octet; the next
// bucket's pointer gives the upper bound.
func (r *Reader) bsearchIPv4Index(ip uint32) (int, bool) {
	base := int(r.header.IPv4IdxBase)
	octet := int((ip >> 24) & 0xFF)
	// Pointer for this bucket (offset +4 into the 8-byte row).
	ptr, ok := r.readUint32At(base + octet*8 + 4)
	if !ok || ptr == 0 {
		return 0, false
	}
	// Upper bound from the next non-empty bucket.
	var nextPtr uint32
	for b := octet + 1; b < 256; b++ {
		np, ok := r.readUint32At(base + b*8 + 4)
		if ok && np != 0 {
			nextPtr = np
			break
		}
	}
	rowSize := r.rowSize
	start := int(ptr)
	recordsEnd := int(r.header.IPv4Base) + int(r.header.IPv4Count)*rowSize
	var end int
	if nextPtr != 0 {
		end = int(nextPtr)
	} else {
		// No upper bound from the index: use the end of the IPv4 record block.
		end = recordsEnd
	}
	if end > recordsEnd {
		end = recordsEnd
	}
	if end > len(r.data) {
		end = len(r.data)
	}
	n := (end - start) / rowSize
	if n <= 0 {
		return start, true
	}
	// Lower-bound search within the bucket's rows: find the first row whose
	// IP-from > ip; the answer is the row just before it.
	lo, hi := 0, n
	for lo < hi {
		mid := lo + (hi-lo)/2
		off := start + mid*rowSize
		from, ok := r.readUint32At(off)
		if !ok {
			return 0, false
		}
		if from <= ip {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == 0 {
		// All rows in this bucket have IP-from > ip → the target is not covered
		// by any range starting in this octet. Fall back to the last non-empty
		// lower bucket (handled by the caller's ErrNotFound).
		return 0, false
	}
	return start + (lo-1)*rowSize, true
}

// lookupIPv6 resolves an IPv6 address via the IPv6 record block (and the
// accelerated IPv6 index when present).
func (r *Reader) lookupIPv6(ip [16]byte) (Record, error) {
	if r.header.IPv6IdxBase != 0 && int(r.header.IPv6IdxBase) < len(r.data) {
		rowOff, ok := r.bsearchIPv6Index(ip)
		if !ok {
			return Record{}, ErrNotFound
		}
		return r.readRowIPv6(rowOff)
	}
	if r.header.IPv6Count == 0 || r.header.IPv6Base == 0 {
		return Record{}, ErrNotFound
	}
	base := int(r.header.IPv6Base)
	rowSize := r.rowSize
	n := int(r.header.IPv6Count)
	// Lower-bound search: find first row whose IP-from > ip; answer is the prior row.
	lo, hi := 0, n
	for lo < hi {
		mid := lo + (hi-lo)/2
		off := base + mid*rowSize
		from, ok := r.readBytesAt(off, 16)
		if !ok {
			return Record{}, ErrNotFound
		}
		if compareBytes(from, ip[:]) <= 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == 0 {
		return Record{}, ErrNotFound
	}
	return r.readRowIPv6(base + (lo-1)*rowSize)
}

// bsearchIPv6Index uses the 65536-bucket IPv6 index block (12 bytes each: 8-byte
// IP-from prefix + 4-byte pointer) to bound a binary search over IPv6 records.
func (r *Reader) bsearchIPv6Index(ip [16]byte) (int, bool) {
	base := int(r.header.IPv6IdxBase)
	hi16 := int(binary.BigEndian.Uint16(ip[:2]))
	ptr, ok := r.readUint32At(base + hi16*12 + 8)
	if !ok || ptr == 0 {
		return 0, false
	}
	var nextPtr uint32
	for b := hi16 + 1; b < 65536; b++ {
		np, ok := r.readUint32At(base + b*12 + 8)
		if ok && np != 0 {
			nextPtr = np
			break
		}
	}
	rowSize := r.rowSize
	start := int(ptr)
	recordsEnd := int(r.header.IPv6Base) + int(r.header.IPv6Count)*rowSize
	var end int
	if nextPtr != 0 {
		end = int(nextPtr)
	} else {
		// No upper bound from the index: use the end of the IPv6 record block.
		end = recordsEnd
	}
	if end > recordsEnd {
		end = recordsEnd
	}
	if end > len(r.data) {
		end = len(r.data)
	}
	n := (end - start) / rowSize
	if n <= 0 {
		return start, true
	}
	// Lower-bound search within the bucket's rows.
	lo, hi := 0, n
	for lo < hi {
		mid := lo + (hi-lo)/2
		off := start + mid*rowSize
		from, ok := r.readBytesAt(off, 16)
		if !ok {
			return 0, false
		}
		if compareBytes(from, ip[:]) <= 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == 0 {
		return 0, false
	}
	return start + (lo-1)*rowSize, true
}

// readRow reads an IPv4 record row at file offset off and decodes the PX11
// fields it recognizes. Unknown / absent columns are left as their zero values.
//
// Column layout (0-indexed; column 0 = IP-from, a single 4-byte uint32):
//
//	0: ip_from, 1: is_proxy, 2: proxy_type, 3: country_short, 4: country_long,
//	5: region, 6: city, 7: isp, 8: domain, 9: usage_type, 10: asn,
//	11: as_name, 12: last_seen, 13: threat
func (r *Reader) readRow(off int) (Record, error) {
	return r.readRowCols(off, 1)
}

// readRowIPv6 reads an IPv6 record row at file offset off. IPv6 records use the
// same database_column count, but the IP-from key is 128-bit (16 bytes) and
// occupies the first 4 columns (columns 0-3); the data fields therefore start
// at column 4 (is_proxy) rather than column 1. Without this offset the IPv6
// path would decode bytes inside the IP-from key as field pointers.
func (r *Reader) readRowIPv6(off int) (Record, error) {
	return r.readRowCols(off, 4)
}

// readRowCols reads a record row at file offset off, decoding data columns
// starting at startCol. For IPv4 startCol=1 (column 0 is the 4-byte IP-from);
// for IPv6 startCol=4 (columns 0-3 are the 16-byte IP-from). The semantic
// mapping (is_proxy, proxy_type, ...) is the same — only the starting column
// differs. Caller must guarantee off is within r.data.
func (r *Reader) readRowCols(off, startCol int) (Record, error) {
	row, ok := r.readBytesAt(off, r.rowSize)
	if !ok {
		return Record{}, fmt.Errorf("ip2location: row at %d out of bounds", off)
	}
	rec := Record{}
	// Field index relative to startCol: field 0 = is_proxy, 1 = proxy_type, ...
	// Map the relative field index to the same column indices readRow used.
	for fieldIdx, col := 0, startCol; col < int(r.header.DatabaseCol) && col*4+4 <= len(row); fieldIdx, col = fieldIdx+1, col+1 {
		ptr := binary.LittleEndian.Uint32(row[col*4 : col*4+4])
		if ptr == 0 {
			continue
		}
		val := r.readString(ptr)
		switch fieldIdx {
		case 0:
			rec.IsProxy = byte(safeAtoi(val))
		case 1:
			rec.ProxyType = val
		case 2:
			rec.CountryCode = val
		case 3:
			rec.Country = val
		case 4:
			rec.Region = val
		case 5:
			rec.City = val
		case 6:
			rec.ISP = val
		case 7:
			rec.Domain = val
		case 8:
			rec.UsageType = val
		case 9:
			rec.ASN = val
		case 10:
			rec.ASName = val
		case 11:
			rec.LastSeen = val
		case 12:
			rec.Threat = val
		}
	}
	return rec, nil
}

// readString reads a length-prefixed string at file offset ptr. Byte 0 is the
// length L (0-255); bytes 1..L are the UTF-8 payload.
func (r *Reader) readString(ptr uint32) string {
	off := int(ptr)
	if off < 0 || off >= len(r.data) {
		return ""
	}
	length := int(r.data[off])
	start := off + 1
	end := start + length
	if end > len(r.data) {
		end = len(r.data)
	}
	return string(r.data[start:end])
}

// readUint32At reads a little-endian uint32 at file offset off.
func (r *Reader) readUint32At(off int) (uint32, bool) {
	if off < 0 || off+4 > len(r.data) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(r.data[off : off+4]), true
}

// readBytesAt returns n bytes at file offset off.
func (r *Reader) readBytesAt(off, n int) ([]byte, bool) {
	if off < 0 || off+n > len(r.data) {
		return nil, false
	}
	return r.data[off : off+n], true
}

// ipToUint32 converts an IPv4 netip.Addr to its uint32 value in big-endian
// (network) order, matching the IP-from keys stored in the BIN file.
func ipToUint32(addr netip.Addr) uint32 {
	b := addr.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// compareBytes returns -1/0/1 comparing a vs b lexicographically (byte order).
func compareBytes(a, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// safeAtoi parses s as a non-negative integer, returning 0 on any error or
// overflow. Used for the is_proxy column which is stored as a string digit.
//
// The is_proxy column is a small enum (0-5), but the same routine is reused for
// ASN backfilling where the value can be a full uint32 ASN (max 4294967295). The
// previous implementation capped the accumulator at 1<<31 (2147483648) and only
// checked for overflow AFTER the addition, so any ASN > 2^31 (a legal uint32)
// was silently zeroed. We now check overflow BEFORE the multiply/add so the
// running total can never wrap, and reject anything exceeding the int range.
func safeAtoi(s string) int {
	const intMax = int(^uint(0) >> 1) // max int for the platform
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		digit := int(c - '0')
		// Guard against overflow BEFORE multiplying: if n*10 would exceed intMax
		// we stop and return 0 rather than wrapping. n is non-negative here.
		if n > (intMax-digit)/10 {
			return 0
		}
		n = n*10 + digit
	}
	return n
}

// Close releases the loaded data. The reader is unusable after Close.
func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data = nil
	r.loaded = false
	return nil
}

// Compile-time interface check.
var _ io.Closer = (*Reader)(nil)
