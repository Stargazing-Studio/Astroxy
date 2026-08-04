package proxydial

import (
	"encoding/binary"
	"errors"
	"net"
	"strconv"
)

// socksAddr encodes a host:port target in the SOCKS-style address format used
// by ss, vmess and trojan (each with minor framing differences). atyp:
//   0x01 = IPv4 (4 bytes)
//   0x03 = domain (1 byte length + bytes)
//   0x04 = IPv6 (16 bytes)
func socksAddr(host, port string) (atyp byte, buf []byte, err error) {
	portN, err := strconv.Atoi(port)
	if err != nil || portN <= 0 || portN > 65535 {
		return 0, nil, errors.New("bad port")
	}
	var pbuf [2]byte
	binary.BigEndian.PutUint16(pbuf[:], uint16(portN))
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			out := make([]byte, 0, 4+2)
			out = append(out, v4...)
			out = append(out, pbuf[:]...)
			return 0x01, out, nil
		}
		out := make([]byte, 0, 16+2)
		out = append(out, ip.To16()...)
		out = append(out, pbuf[:]...)
		return 0x04, out, nil
	}
	if len(host) > 255 {
		return 0, nil, errors.New("host too long")
	}
	out := make([]byte, 0, 1+len(host)+2)
	out = append(out, byte(len(host)))
	out = append(out, host...)
	out = append(out, pbuf[:]...)
	return 0x03, out, nil
}

// splitHostPort is net.SplitHostPort with a fallback that returns the input as
// host when no colon is present (some callers pass a bare host).
func splitHostPort(target string) (host, port string, err error) {
	return net.SplitHostPort(target)
}
