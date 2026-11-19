package ipquality

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/netip"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// PX11 layout: 64-byte header, one-based row addresses, 16-bit indexes, LE keys.
func qualityTestBIN(ipv6, indexed bool) []byte {
	const cols = 13
	keySize := 4
	countAt, baseAt, indexAt := 5, 9, 21
	if ipv6 {
		keySize = 16
		countAt, baseAt, indexAt = 13, 17, 25
	}
	rowSize := keySize + (cols-1)*4
	out := make([]byte, 64)
	out[0], out[1], out[2], out[3], out[4], out[29] = 11, cols, 26, 1, 1, 2
	if indexed {
		binary.LittleEndian.PutUint32(out[indexAt:], uint32(len(out)+1))
		for range 65536 {
			out = binary.LittleEndian.AppendUint32(out, 0)
			out = binary.LittleEndian.AppendUint32(out, 3)
		}
	}
	base := len(out)
	binary.LittleEndian.PutUint32(out[countAt:], 4)
	binary.LittleEndian.PutUint32(out[baseAt:], uint32(base+1))
	out = append(out, make([]byte, 5*rowSize)...)
	strings := func(s string) uint32 {
		if s == "" {
			s = "-"
		}
		offset := uint32(len(out))
		out = append(out, byte(len(s)))
		out = append(out, s...)
		return offset
	}
	for i, kind := range []string{"VPN", "DCH", "TOR", "RES"} {
		off := base + i*rowSize
		if ipv6 {
			out[off+15] = byte(i * 0x30)
		} else {
			binary.LittleEndian.PutUint32(out[off:], uint32(i)*0x30000000)
		}
		country := strings("US")
		strings("United States")
		fields := []uint32{strings(kind), country, strings("Region"), strings("City"), strings("ISP"), strings("example.test"), strings("ISP"), strings("3000000000"), strings("Test ASN"), strings("1"), strings(""), strings("")}
		for col, ptr := range fields {
			binary.LittleEndian.PutUint32(out[off+keySize+col*4:], ptr)
		}
	}
	for i := 0; i < keySize; i++ {
		out[base+4*rowSize+i] = 255
	}
	out = append(out, make([]byte, 256)...)
	binary.LittleEndian.PutUint32(out[31:], uint32(len(out)))
	return out
}

func TestBINLookupAndQuality(t *testing.T) {
	for _, ipv6 := range []bool{false, true} {
		for _, indexed := range []bool{false, true} {
			t.Run(fmt.Sprintf("ipv6=%v/indexed=%v", ipv6, indexed), func(t *testing.T) {
				r, err := NewFromBytes(qualityTestBIN(ipv6, indexed))
				require.NoError(t, err)
				defer r.Close()
				require.Equal(t, uint32(2), r.Header().ProductCode)
				e := New()
				e.SetIP2(r)
				addresses := []string{"1.0.0.1", "48.0.0.0", "96.0.0.0", "144.0.0.0"}
				if ipv6 {
					addresses = []string{"::1", "3000::1", "6000::1", "9000::1"}
				}
				for i, ip := range addresses {
					rec, err := r.Lookup(ip)
					require.NoError(t, err)
					require.Equal(t, "US", rec.CountryCode)
					require.Equal(t, "United States", rec.Country)
					require.Equal(t, "3000000000", rec.ASN)
					q := e.Evaluate(context.Background(), ip)
					require.Equal(t, []string{TypeVPN, TypeDatacenter, TypeTor, TypeProxy}[i], q.Type)
					require.Equal(t, []int{30, 60, 15, 50}[i], q.Score)
					require.Equal(t, 3000000000, q.ASN)
				}
				if !ipv6 {
					rec, err := r.Lookup("::ffff:1.0.0.1")
					require.NoError(t, err)
					require.Equal(t, "VPN", rec.ProxyType)
					_, err = r.Lookup("2001:db8::1")
					require.ErrorIs(t, err, ErrNotFound)
				}
				_, err = r.Lookup("bad-ip")
				require.Error(t, err)
				require.NoError(t, r.Close())
				require.NoError(t, r.Close())
				_, err = r.Lookup("1.0.0.1")
				require.Error(t, err)
			})
		}
	}
}

func TestBINRejectsMalformedData(t *testing.T) {
	for name, corrupt := range map[string]func([]byte) []byte{
		"header":        func(d []byte) []byte { return d[:33] },
		"geo_database":  func(d []byte) []byte { d[29] = 1; return d },
		"database_type": func(d []byte) []byte { d[0] = 255; return d },
		"columns":       func(d []byte) []byte { d[1] = 255; return d },
		"rows":          func(d []byte) []byte { binary.LittleEndian.PutUint32(d[5:], 1000000); return d },
		"index":         func(d []byte) []byte { binary.LittleEndian.PutUint32(d[21:], uint32(len(d))); return d },
		"index_range":   func(d []byte) []byte { binary.LittleEndian.PutUint32(d[68:], 9999); return d },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewFromBytes(corrupt(qualityTestBIN(false, true)))
			require.Error(t, err)
		})
	}
	data := qualityTestBIN(false, false)
	base := binary.LittleEndian.Uint32(data[9:13]) - 1
	binary.LittleEndian.PutUint32(data[base+4:], 0xffffffff)
	r, err := NewFromBytes(data)
	require.NoError(t, err)
	defer r.Close()
	_, err = r.Lookup("1.0.0.1")
	require.Error(t, err)
}

func TestBINConcurrentReloadAndLookup(t *testing.T) {
	data := qualityTestBIN(true, false)
	r, err := NewFromBytes(data)
	require.NoError(t, err)
	defer r.Close()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				other, err := NewFromBytes(data)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := r.Lookup(netip.IPv6Loopback().String()); err != nil {
					t.Error(err)
				}
				_ = other.Close()
			}
		}()
	}
	wg.Wait()
}
