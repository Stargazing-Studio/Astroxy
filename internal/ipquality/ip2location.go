package ipquality

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"sync"

	ip2proxy "github.com/ip2location/ip2proxy-go/v4"
)

type BinHeader struct {
	DatabaseType byte
	DatabaseCol  byte
	Year         byte
	Month        byte
	Day          byte
	IPv4Count    uint32
	IPv4Base     uint32
	IPv6Count    uint32
	IPv6Base     uint32
	IPv4IdxBase  uint32
	IPv6IdxBase  uint32
	ProductCode  uint32
}

type Record struct {
	IsProxy     int8
	ProxyType   string
	CountryCode string
	Country     string
	Region      string
	City        string
	ISP         string
	Domain      string
	UsageType   string
	ASN         string
	ASName      string
	LastSeen    string
	Threat      string
}

type Reader struct {
	mu     sync.RWMutex
	db     *ip2proxy.DB
	header BinHeader
}

// The SDK initializes package globals when opening a database.
var ip2SDKGate sync.RWMutex

type memoryBIN struct{ *bytes.Reader }

func (memoryBIN) Close() error { return nil }

func (r memoryBIN) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 || offset >= r.Size() {
		return 0, io.ErrUnexpectedEOF
	}
	return r.Reader.ReadAt(p, offset)
}

func Open(path string) (*Reader, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return NewFromBytes(data)
}

// NewFromBytes retains data; callers must not mutate it after handoff.
func NewFromBytes(data []byte) (*Reader, error) {
	if len(data) < 64 {
		return nil, errors.New("ip2proxy: truncated BIN header")
	}
	h := BinHeader{DatabaseType: data[0], DatabaseCol: data[1], Year: data[2], Month: data[3], Day: data[4],
		IPv4Count: binary.LittleEndian.Uint32(data[5:9]), IPv4Base: binary.LittleEndian.Uint32(data[9:13]),
		IPv6Count: binary.LittleEndian.Uint32(data[13:17]), IPv6Base: binary.LittleEndian.Uint32(data[17:21]),
		IPv4IdxBase: binary.LittleEndian.Uint32(data[21:25]), IPv6IdxBase: binary.LittleEndian.Uint32(data[25:29]), ProductCode: uint32(data[29])}
	columns := [...]byte{0, 2, 3, 5, 6, 7, 8, 10, 11, 12, 12, 13, 14}
	if h.DatabaseType == 0 || int(h.DatabaseType) >= len(columns) || h.DatabaseCol != columns[h.DatabaseType] || (h.ProductCode != 2 && h.Year >= 21) {
		return nil, errors.New("ip2proxy: expected a supported IP2Proxy PX BIN database")
	}
	for _, block := range []struct{ base, count, index, stride, key uint32 }{
		{h.IPv4Base, h.IPv4Count, h.IPv4IdxBase, uint32(h.DatabaseCol) * 4, 4},
		{h.IPv6Base, h.IPv6Count, h.IPv6IdxBase, uint32(h.DatabaseCol)*4 + 12, 16},
	} {
		if block.count == 0 {
			continue
		}
		// BIN row/index addresses are one-based; rows end with a sentinel IP.
		end := uint64(block.base) - 1 + uint64(block.count)*uint64(block.stride) + uint64(block.key)
		if block.base < 65 || end > uint64(len(data)) {
			return nil, errors.New("ip2proxy: truncated record block")
		}
		if block.index != 0 {
			if block.index < 65 || uint64(block.index)-1+65536*8 > uint64(len(data)) {
				return nil, errors.New("ip2proxy: truncated index")
			}
			for off := uint64(block.index) - 1; off < uint64(block.index)-1+65536*8; off += 8 {
				low, high := binary.LittleEndian.Uint32(data[off:off+4]), binary.LittleEndian.Uint32(data[off+4:off+8])
				if low > high || high > block.count {
					return nil, errors.New("ip2proxy: invalid index range")
				}
			}
		}
	}
	ip2SDKGate.Lock()
	db, err := ip2proxy.OpenDBWithReader(memoryBIN{bytes.NewReader(data)})
	ip2SDKGate.Unlock()
	if err != nil {
		return nil, err
	}
	return &Reader{db: db, header: h}, nil
}

func (r *Reader) Header() BinHeader { return r.header }

var ErrNotFound = errors.New("ip2proxy: IP not found")

func (r *Reader) Lookup(ip string) (Record, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return Record{}, fmt.Errorf("ip2proxy: invalid IP: %w", err)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.db == nil {
		return Record{}, errors.New("ip2proxy: reader closed")
	}
	if (addr.Unmap().Is4() && r.header.IPv4Count == 0) || (!addr.Unmap().Is4() && r.header.IPv6Count == 0) {
		return Record{}, ErrNotFound
	}
	ip2SDKGate.RLock()
	rec, err := r.db.GetAll(addr.Unmap().String())
	ip2SDKGate.RUnlock()
	if err != nil {
		return Record{}, err
	}
	if rec.IsProxy < 0 {
		return Record{}, ErrNotFound
	}
	return Record{IsProxy: rec.IsProxy, ProxyType: ip2Value(rec.ProxyType), CountryCode: ip2Value(rec.CountryShort), Country: ip2Value(rec.CountryLong),
		Region: ip2Value(rec.Region), City: ip2Value(rec.City), ISP: ip2Value(rec.Isp), Domain: ip2Value(rec.Domain), UsageType: ip2Value(rec.UsageType),
		ASN: ip2Value(rec.Asn), ASName: ip2Value(rec.As), LastSeen: ip2Value(rec.LastSeen), Threat: ip2Value(rec.Threat)}, nil
}

func ip2Value(s string) string {
	if s == "-" || s == "NOT SUPPORTED" {
		return ""
	}
	return s
}

func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.db == nil {
		return nil
	}
	err := r.db.Close()
	r.db = nil
	return err
}

func safeAtoi(s string) int {
	const intMax = int(^uint(0) >> 1)
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		digit := int(c - '0')
		if n > (intMax-digit)/10 {
			return 0
		}
		n = n*10 + digit
	}
	return n
}
